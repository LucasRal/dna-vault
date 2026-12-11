package store

import (
	"context"
	"testing"
	"time"
)

// failedVerification brings a package to `failed` at the verify step: it
// still has its upload, its design and the lab's read.
func failedVerification(t *testing.T, st *Store) string {
	t.Helper()
	id := written(t, st)
	job := claimVerify(t, st)
	err := st.FailVerify(context.Background(), VerifyFailure{
		JobID: job.ID, PackageID: id, Worker: "worker-a", Reason: "does not match", Detail: "checksums",
	})
	if err != nil {
		t.Fatalf("FailVerify failed: %v", err)
	}
	return id
}

func TestAFailedPackageIsCleanedUpOnlyAfterItsRetention(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	id := failedVerification(t, st)
	// A package that is not failed is never listed, however old.
	other := awaitingWrite(t, st)

	// Within the retention: the files stay, for whoever looks into it.
	due, err := st.FailedToPurge(ctx, 24*time.Hour)
	if err != nil {
		t.Fatalf("FailedToPurge failed: %v", err)
	}
	if len(due) != 0 {
		t.Fatalf("listed before the retention is over: %+v", due)
	}

	// Past the retention: listed, with every object it still has.
	due, err = st.FailedToPurge(ctx, 0)
	if err != nil {
		t.Fatalf("FailedToPurge failed: %v", err)
	}
	if len(due) != 1 || due[0].PackageID != id {
		t.Fatalf("due = %+v, want only the failed package (not %s)", due, other)
	}
	if len(due[0].Keys) != 3 {
		t.Fatalf("keys = %v, want the upload, the design and the read", due[0].Keys)
	}
}

func TestPurgingAFailedPackageClearsItsFilesAndKeepsItFailed(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	id := failedVerification(t, st)

	if err := st.PurgeFailed(ctx, id); err != nil {
		t.Fatalf("PurgeFailed failed: %v", err)
	}

	if n := count(t, st, "packages", "id = $1 AND status = 'failed' AND failure_reason IS NOT NULL AND upload_key IS NULL AND design_key IS NULL AND purged_at IS NOT NULL", id); n != 1 {
		t.Errorf("the package is not failed, purged and without file pointers")
	}
	if n := count(t, st, "jobs", "package_id = $1 AND reads_key IS NOT NULL", id); n != 0 {
		t.Errorf("%d jobs still point at the deleted read", n)
	}
	if n := count(t, st, "audit_events", "package_id = $1 AND actor = 'worker' AND action = 'package.purged' AND detail->>'reason' = 'failed'", id); n != 1 {
		t.Errorf("%d package.purged audit events, want 1", n)
	}
	// Done once: not listed again, and a repeat changes nothing.
	if due, _ := st.FailedToPurge(ctx, 0); len(due) != 0 {
		t.Errorf("still listed after the purge: %+v", due)
	}
	if err := st.PurgeFailed(ctx, id); err != nil {
		t.Errorf("a repeated PurgeFailed failed: %v", err)
	}
	if n := count(t, st, "audit_events", "package_id = $1 AND action = 'package.purged'", id); n != 1 {
		t.Errorf("%d package.purged audit events after a repeat, want 1", n)
	}
}

func TestPurgeFailedRefusesAPackageThatIsNotFailed(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	id := awaitingWrite(t, st)

	if err := st.PurgeFailed(ctx, id); err == nil {
		t.Errorf("PurgeFailed was accepted for a package that is not failed")
	}
	if n := count(t, st, "packages", "id = $1 AND upload_key IS NOT NULL AND purged_at IS NULL", id); n != 1 {
		t.Errorf("a live package lost its file pointer")
	}
}

func TestEveryKindOfFailureIsCleanedUp(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()

	// Failed at encode: only the upload exists.
	p := uploadPackages(t, st, 1)[0]
	job, err := st.ClaimJob(ctx, "worker-a", workerKinds)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.FailEncode(ctx, EncodeFailure{JobID: job.ID, PackageID: p.ID, Worker: "worker-a", Reason: "r", Detail: "d"}); err != nil {
		t.Fatal(err)
	}
	// Rejected by the operator: the upload and the design exist.
	rejected := awaitingWrite(t, st)
	labJob, err := st.ClaimLabJob(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.FailLabJob(ctx, labJob.ID, "not today"); err != nil {
		t.Fatal(err)
	}

	due, err := st.FailedToPurge(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	keys := map[string]int{}
	for _, d := range due {
		keys[d.PackageID] = len(d.Keys)
	}
	if len(due) != 2 || keys[p.ID] != 1 || keys[rejected] != 2 {
		t.Errorf("due = %+v, want the encode failure (1 key) and the rejection (2 keys)", due)
	}
}
