package store

import (
	"context"
	"testing"
	"time"
)

func TestAVerifiedPackageNeverFails(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	id := written(t, st)
	job := claimVerify(t, st)
	result := VerifyResult{JobID: job.ID, PackageID: id, Worker: "worker-a"}
	if err := st.MarkVerified(ctx, result); err != nil {
		t.Fatalf("MarkVerified failed: %v", err)
	}

	// The purge is abandoned five times in a row: two more than the limit
	// that fails any other job. Each time the job goes back to the queue.
	for attempt := 1; attempt <= 5; attempt++ {
		makeStale(t, st, job.ID)
		requeued, failed, err := st.RequeueStaleJobs(ctx, workerKinds, 5*time.Minute, 3)
		if err != nil {
			t.Fatalf("attempt %d: RequeueStaleJobs failed: %v", attempt, err)
		}
		if requeued != 1 || failed != 0 {
			t.Fatalf("attempt %d: requeued %d, failed %d; want 1, 0", attempt, requeued, failed)
		}
		if got := packageStatus(t, st, id); got != "written" {
			t.Fatalf("attempt %d: package status = %s, want written", attempt, got)
		}
		job = claimVerify(t, st)
		if !job.Verified {
			t.Fatalf("attempt %d: the retry does not know the check already passed", attempt)
		}
	}
	if job.Attempts != 6 {
		t.Errorf("attempts = %d, want 6", job.Attempts)
	}

	// The sixth attempt finishes the purge: the package is vaulted.
	if err := st.CompleteVerify(ctx, result); err != nil {
		t.Fatalf("CompleteVerify failed: %v", err)
	}
	if got := packageStatus(t, st, id); got != "vaulted" {
		t.Errorf("package status = %s, want vaulted", got)
	}
}

func TestNoPathFailsAVerifiedPackage(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	id := written(t, st)
	job := claimVerify(t, st)
	if err := st.MarkVerified(ctx, VerifyResult{JobID: job.ID, PackageID: id, Worker: "worker-a"}); err != nil {
		t.Fatal(err)
	}

	// A late "the check failed" report, after the check was recorded as passed.
	err := st.FailVerify(ctx, VerifyFailure{JobID: job.ID, PackageID: id, Worker: "worker-a", Reason: "late", Detail: "late"})
	if err == nil {
		t.Errorf("FailVerify was accepted for a verified package")
	}
	// And the database itself refuses it, whatever code asks.
	_, err = st.pool.Exec(ctx, `UPDATE packages SET status = 'failed', failure_reason = 'x' WHERE id = $1`, id)
	if err == nil {
		t.Errorf("the database accepted a verified package as failed")
	}
	if got := packageStatus(t, st, id); got != "written" {
		t.Errorf("package status = %s, want written", got)
	}
	// The job is still claimed and can still finish the purge.
	if n := count(t, st, "jobs", "id = $1 AND status = 'claimed'", job.ID); n != 1 {
		t.Errorf("the verify job is no longer claimed")
	}
}
