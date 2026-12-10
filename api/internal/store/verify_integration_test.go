package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// written brings a fresh package to `written`: encoded, claimed by the lab,
// read back and reported done. A verify job is then queued for the worker.
func written(t *testing.T, st *Store) string {
	t.Helper()
	ctx := context.Background()
	id := awaitingWrite(t, st)
	job, err := st.ClaimLabJob(ctx)
	if err != nil {
		t.Fatalf("ClaimLabJob failed: %v", err)
	}
	if err := st.SetLabJobReads(ctx, job.ID, "reads/"+job.ID+".fasta", nil); err != nil {
		t.Fatalf("SetLabJobReads failed: %v", err)
	}
	if err := st.CompleteLabJob(ctx, job.ID); err != nil {
		t.Fatalf("CompleteLabJob failed: %v", err)
	}
	return id
}

func claimVerify(t *testing.T, st *Store) Job {
	t.Helper()
	job, err := st.ClaimJob(context.Background(), "worker-a", []string{"encode", "verify"})
	if err != nil {
		t.Fatalf("ClaimJob failed: %v", err)
	}
	if job.Kind != "verify" {
		t.Fatalf("claimed a %s job, want verify", job.Kind)
	}
	return job
}

func TestAVerifyJobCarriesWhatTheWorkerNeeds(t *testing.T) {
	st := newTestStore(t)
	id := written(t, st)

	job := claimVerify(t, st)

	if job.PackageID != id || job.SHA256 == "" || job.Verified {
		t.Errorf("unexpected job: %+v", job)
	}
	if job.UploadKey == nil || job.DesignKey == nil || job.ReadsKey == nil {
		t.Fatalf("missing keys: upload %v, design %v, reads %v", job.UploadKey, job.DesignKey, job.ReadsKey)
	}
	if *job.UploadKey != "uploads/"+id || *job.DesignKey != "designs/"+id+".fasta" {
		t.Errorf("keys: %s, %s", *job.UploadKey, *job.DesignKey)
	}
}

func TestAMatchIsRecordedBeforeThePurgeAndSurvivesARequeue(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	id := written(t, st)
	job := claimVerify(t, st)

	err := st.MarkVerified(ctx, VerifyResult{JobID: job.ID, PackageID: id, Worker: "worker-a"})
	if err != nil {
		t.Fatalf("MarkVerified failed: %v", err)
	}

	// Recorded, but nothing else moved: the files are not deleted yet.
	if got := packageStatus(t, st, id); got != "written" {
		t.Errorf("package status = %s, want written", got)
	}
	if n := count(t, st, "packages", "id = $1 AND verified_at IS NOT NULL AND upload_key IS NOT NULL AND purged_at IS NULL", id); n != 1 {
		t.Errorf("the package is not marked verified with its keys kept")
	}
	if n := count(t, st, "audit_events", "package_id = $1 AND actor = 'worker' AND action = 'package.verified'", id); n != 1 {
		t.Errorf("%d package.verified audit events, want 1", n)
	}

	// The worker dies here. The claim goes stale and the job is handed out
	// again: the new attempt is told the check already passed.
	makeStale(t, st, job.ID)
	if requeued, _, err := st.RequeueStaleJobs(ctx, []string{"encode", "verify"}, 5*time.Minute, 3); err != nil || requeued != 1 {
		t.Fatalf("requeued %d, err %v; want 1", requeued, err)
	}
	again := claimVerify(t, st)
	if again.ID != job.ID || !again.Verified || again.Attempts != 2 {
		t.Errorf("second claim = %+v; want the same job, verified, attempt 2", again)
	}
	if again.UploadKey == nil || again.ReadsKey == nil {
		t.Errorf("the keys are gone before the purge was recorded")
	}
}

func TestCompleteVerifyPurgesAndVaults(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	id := written(t, st)
	job := claimVerify(t, st)
	result := VerifyResult{JobID: job.ID, PackageID: id, Worker: "worker-a"}
	if err := st.MarkVerified(ctx, result); err != nil {
		t.Fatal(err)
	}

	if err := st.CompleteVerify(ctx, result); err != nil {
		t.Fatalf("CompleteVerify failed: %v", err)
	}

	pkg, err := st.GetPackage(ctx, "demo", id)
	if err != nil {
		t.Fatal(err)
	}
	if pkg.Status != "vaulted" || pkg.UploadKey != nil || pkg.DesignKey != nil || pkg.PurgedAt == nil {
		t.Errorf("package: status %s, upload %v, design %v, purged %v; want vaulted with no keys", pkg.Status, pkg.UploadKey, pkg.DesignKey, pkg.PurgedAt)
	}
	// No row anywhere still points at a deleted object.
	if n := count(t, st, "jobs", "package_id = $1 AND reads_key IS NOT NULL", id); n != 0 {
		t.Errorf("%d jobs still point at the deleted read", n)
	}
	if n := count(t, st, "jobs", "id = $1 AND status = 'done'", job.ID); n != 1 {
		t.Errorf("the verify job is not done")
	}
	for _, action := range []string{"package.purged", "package.vaulted"} {
		if n := count(t, st, "audit_events", "package_id = $1 AND actor = 'worker' AND action = $2", id, action); n != 1 {
			t.Errorf("%d audit events %q, want 1", n, action)
		}
	}
}

func TestCompleteVerifyNeedsTheRecordedCheckAndTheClaim(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	id := written(t, st)
	job := claimVerify(t, st)

	// Not verified: the purge cannot be recorded.
	err := st.CompleteVerify(ctx, VerifyResult{JobID: job.ID, PackageID: id, Worker: "worker-a"})
	if err == nil {
		t.Fatal("CompleteVerify succeeded for a package that was never verified")
	}
	// Another worker's claim: refused.
	err = st.MarkVerified(ctx, VerifyResult{JobID: job.ID, PackageID: id, Worker: "worker-b"})
	if !errors.Is(err, ErrJobLost) {
		t.Errorf("MarkVerified by another worker: err = %v, want ErrJobLost", err)
	}
	if got := packageStatus(t, st, id); got != "written" {
		t.Errorf("package status = %s, want written: nothing may change", got)
	}
}

func TestFailVerifyFailsThePackageAndKeepsEveryPointer(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	id := written(t, st)
	job := claimVerify(t, st)

	err := st.FailVerify(ctx, VerifyFailure{
		JobID: job.ID, PackageID: id, Worker: "worker-a",
		Reason: "The sequence read back from the vault did not match the file.",
		Detail: "sha256 of the decoded read: aaaa, recorded at upload: bbbb",
	})
	if err != nil {
		t.Fatalf("FailVerify failed: %v", err)
	}

	pkg, err := st.GetPackage(ctx, "demo", id)
	if err != nil {
		t.Fatal(err)
	}
	if pkg.Status != "failed" || pkg.FailureReason == nil {
		t.Errorf("package: status %s, reason %v; want failed with a reason", pkg.Status, pkg.FailureReason)
	}
	// Nothing was deleted, so every pointer is kept for whoever investigates.
	if pkg.UploadKey == nil || pkg.DesignKey == nil || pkg.PurgedAt != nil {
		t.Errorf("pointers: upload %v, design %v, purged %v; want both keys and no purge", pkg.UploadKey, pkg.DesignKey, pkg.PurgedAt)
	}
	if n := count(t, st, "jobs", "package_id = $1 AND reads_key IS NOT NULL", id); n == 0 {
		t.Errorf("the pointer to the read was dropped")
	}
	if n := count(t, st, "audit_events", "package_id = $1 AND action = 'package.failed' AND detail->>'step' = 'verify'", id); n != 1 {
		t.Errorf("%d package.failed audit events for the verify step, want 1", n)
	}
}
