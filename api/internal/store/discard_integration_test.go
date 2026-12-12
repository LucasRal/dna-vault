package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// claimDiscard claims the lab's next job and checks it is a discard.
func claimDiscard(t *testing.T, st *Store) LabJob {
	t.Helper()
	job, err := st.ClaimLabJob(context.Background())
	if err != nil {
		t.Fatalf("ClaimLabJob failed: %v", err)
	}
	if job.Kind != "discard" {
		t.Fatalf("claimed a %s job, want discard", job.Kind)
	}
	return job
}

func TestAFailedVerificationQueuesADiscardJobForTheLab(t *testing.T) {
	st := newTestStore(t)
	// The sequence was written to the vault, then the read-back did not
	// match. The package is failed; its sequence is still in the vault.
	id := failedVerification(t, st)

	if n := count(t, st, "jobs", "package_id = $1 AND kind = 'discard' AND status = 'queued'", id); n != 1 {
		t.Fatalf("%d queued discard jobs, want 1", n)
	}
	if n := count(t, st, "audit_events", "package_id = $1 AND actor = 'worker' AND action = 'discard.requested'", id); n != 1 {
		t.Errorf("%d discard.requested audit events, want 1", n)
	}

	// The lab is told which package, and why: the package's failure reason.
	job := claimDiscard(t, st)
	if job.PackageID != id {
		t.Errorf("the discard is for package %s, want %s", job.PackageID, id)
	}
	if job.Reason == nil || *job.Reason != "does not match" {
		t.Errorf("reason = %v, want the reason the verification failed", job.Reason)
	}
}

func TestAWriteJobCarriesNoReason(t *testing.T) {
	st := newTestStore(t)
	awaitingWrite(t, st)

	job, err := st.ClaimLabJob(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if job.Kind != "write" || job.Reason != nil {
		t.Errorf("kind %s with reason %v; want write with none", job.Kind, job.Reason)
	}
}

func TestAVerificationThatPassesQueuesNoDiscard(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	id := written(t, st)
	job := claimVerify(t, st)
	result := VerifyResult{JobID: job.ID, PackageID: id, Worker: "worker-a"}
	if err := st.MarkVerified(ctx, result); err != nil {
		t.Fatal(err)
	}
	if err := st.CompleteVerify(ctx, result); err != nil {
		t.Fatal(err)
	}

	if n := count(t, st, "jobs", "kind = 'discard'"); n != 0 {
		t.Errorf("%d discard jobs for a vaulted package, want 0", n)
	}
}

func TestAnAbandonedVerificationAlsoQueuesADiscard(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	id := written(t, st)

	// The verify job is abandoned three times: the package fails without
	// ever being verified, and its sequence is in the vault all the same.
	for attempt := 1; attempt <= 3; attempt++ {
		job := claimVerify(t, st)
		makeStale(t, st, job.ID)
		if _, _, err := st.RequeueStaleJobs(ctx, workerKinds, 5*time.Minute, 3); err != nil {
			t.Fatal(err)
		}
	}

	if got := packageStatus(t, st, id); got != "failed" {
		t.Fatalf("package status = %s, want failed", got)
	}
	if n := count(t, st, "jobs", "package_id = $1 AND kind = 'discard' AND status = 'queued'", id); n != 1 {
		t.Errorf("%d queued discard jobs, want 1", n)
	}
}

func TestAPackageThatFailedBeforeTheVaultQueuesNoDiscard(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	// Rejected by the operator at the write step: nothing was ever written.
	awaitingWrite(t, st)
	job, err := st.ClaimLabJob(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.FailLabJob(ctx, job.ID, "not today"); err != nil {
		t.Fatal(err)
	}

	if n := count(t, st, "jobs", "kind = 'discard'"); n != 0 {
		t.Errorf("%d discard jobs for a package that never reached the vault, want 0", n)
	}
}

func TestCompletingADiscardNeedsNoReadAndLeavesThePackageFailed(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	id := failedVerification(t, st)
	job := claimDiscard(t, st)

	// A write job cannot be completed without a read-back. A discard has
	// nothing to send: completing it is the whole report.
	if err := st.CompleteLabJob(ctx, job.ID); err != nil {
		t.Fatalf("CompleteLabJob failed: %v", err)
	}

	if n := count(t, st, "jobs", "id = $1 AND status = 'done' AND finished_at IS NOT NULL", job.ID); n != 1 {
		t.Errorf("the discard job is not done")
	}
	if n := count(t, st, "packages", "id = $1 AND status = 'failed' AND failure_reason = 'does not match'", id); n != 1 {
		t.Errorf("the package is no longer failed with its reason")
	}
	// Nothing follows a discard: no verify job, no second discard.
	if n := count(t, st, "jobs", "package_id = $1 AND status = 'queued'", id); n != 0 {
		t.Errorf("%d jobs queued after the discard, want 0", n)
	}
	if n := count(t, st, "audit_events", "package_id = $1 AND actor = 'lab' AND action = 'package.discarded' AND detail->>'job_id' = $2", id, job.ID); n != 1 {
		t.Errorf("%d package.discarded audit events, want 1", n)
	}
	// Reported twice (the answer got lost): still fine, still one event.
	if err := st.CompleteLabJob(ctx, job.ID); err != nil {
		t.Errorf("a repeated CompleteLabJob failed: %v", err)
	}
	if n := count(t, st, "audit_events", "package_id = $1 AND action = 'package.discarded'", id); n != 1 {
		t.Errorf("%d package.discarded audit events after a repeat, want 1", n)
	}
}

func TestRejectingADiscardFailsTheJobAndRecordsTheOperatorsReason(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	id := failedVerification(t, st)
	job := claimDiscard(t, st)

	if err := st.FailLabJob(ctx, job.ID, "Keep it: we want to look at this one."); err != nil {
		t.Fatalf("FailLabJob failed: %v", err)
	}

	if n := count(t, st, "jobs", "id = $1 AND status = 'failed' AND failure_reason = 'Keep it: we want to look at this one.'", job.ID); n != 1 {
		t.Errorf("the discard job is not failed with the operator's reason")
	}
	// The package keeps ITS reason: why it failed, not why the lab kept it.
	if n := count(t, st, "packages", "id = $1 AND status = 'failed' AND failure_reason = 'does not match'", id); n != 1 {
		t.Errorf("the package's own failure reason was changed")
	}
	if n := count(t, st, "audit_events", "package_id = $1 AND actor = 'lab' AND action = 'discard.rejected' AND detail->>'reason' = 'Keep it: we want to look at this one.'", id); n != 1 {
		t.Errorf("%d discard.rejected audit events with the reason, want 1", n)
	}
}

func TestADiscardJobHasNoDesignAndTakesNoReads(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	failedVerification(t, st)
	job := claimDiscard(t, st)

	if _, err := st.LabJobDesignKey(ctx, job.ID); !errors.Is(err, ErrNotAWriteJob) {
		t.Errorf("asking a discard job for a design gave %v, want ErrNotAWriteJob", err)
	}
	if err := st.SetLabJobReads(ctx, job.ID, "reads/x.fasta", nil); !errors.Is(err, ErrNoReadsWanted) {
		t.Errorf("sending reads for a discard job gave %v, want ErrNoReadsWanted", err)
	}
}
