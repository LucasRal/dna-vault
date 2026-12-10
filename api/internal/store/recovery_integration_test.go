package store

import (
	"context"
	"errors"
	"testing"
)

// vaulted brings a fresh package all the way to `vaulted`.
func vaulted(t *testing.T, st *Store) string {
	t.Helper()
	ctx := context.Background()
	id := written(t, st)
	job := claimVerify(t, st)
	result := VerifyResult{JobID: job.ID, PackageID: id, Worker: "worker-a"}
	if err := st.MarkVerified(ctx, result); err != nil {
		t.Fatalf("MarkVerified failed: %v", err)
	}
	if err := st.CompleteVerify(ctx, result); err != nil {
		t.Fatalf("CompleteVerify failed: %v", err)
	}
	return id
}

// readJob requests a recovery and has the lab claim the read job.
func readJob(t *testing.T, st *Store, id string) (Recovery, LabJob) {
	t.Helper()
	ctx := context.Background()
	recovery, err := st.RequestRecovery(ctx, "demo", id)
	if err != nil {
		t.Fatalf("RequestRecovery failed: %v", err)
	}
	job, err := st.ClaimLabJob(ctx)
	if err != nil {
		t.Fatalf("ClaimLabJob failed: %v", err)
	}
	if job.Kind != "read" || job.PackageID != id {
		t.Fatalf("the lab claimed %+v, want the read job", job)
	}
	return recovery, job
}

func TestRecoveryOfANonVaultedPackageIsRefused(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()

	// Three packages stopped at three earlier points of the lifecycle. The
	// furthest one is made first: the helpers always claim the oldest job.
	writtenID := written(t, st)
	waiting := awaitingWrite(t, st)
	uploaded := uploadPackages(t, st, 1)[0].ID

	for _, tc := range []struct{ id, status string }{
		{uploaded, "uploaded"}, {waiting, "awaiting_write"}, {writtenID, "written"},
	} {
		_, err := st.RequestRecovery(ctx, "demo", tc.id)
		var statusErr *PackageStatusError
		if !errors.As(err, &statusErr) || statusErr.Status != tc.status {
			t.Errorf("%s: err = %v, want a PackageStatusError for %s", tc.status, err, tc.status)
		}
		if got := packageStatus(t, st, tc.id); got != tc.status {
			t.Errorf("%s: the package moved to %s", tc.status, got)
		}
	}
	if n := count(t, st, "recovery_requests", "true"); n != 0 {
		t.Errorf("%d recovery requests were created, want 0", n)
	}
	if n := count(t, st, "jobs", "kind = 'read'"); n != 0 {
		t.Errorf("%d read jobs were queued, want 0", n)
	}
}

func TestRequestingRecoveryQueuesAReadJob(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	id := vaulted(t, st)

	recovery, err := st.RequestRecovery(ctx, "demo", id)
	if err != nil {
		t.Fatalf("RequestRecovery failed: %v", err)
	}

	if recovery.Status != "requested" || recovery.PackageID != id || recovery.ErrorRate != nil || recovery.FinishedAt != nil {
		t.Errorf("unexpected recovery: %+v", recovery)
	}
	if got := packageStatus(t, st, id); got != "recovery_requested" {
		t.Errorf("package status = %s, want recovery_requested", got)
	}
	if n := count(t, st, "jobs", "package_id = $1 AND kind = 'read' AND status = 'queued' AND recovery_request_id = $2", id, recovery.ID); n != 1 {
		t.Errorf("%d queued read jobs for the request, want 1", n)
	}
	if n := count(t, st, "audit_events", "package_id = $1 AND actor = 'customer:demo' AND action = 'recovery.requested'", id); n != 1 {
		t.Errorf("%d recovery.requested audit events, want 1", n)
	}
	// The package shows its request.
	pkg, err := st.GetPackage(ctx, "demo", id)
	if err != nil || pkg.LatestRecovery == nil || pkg.LatestRecovery.ID != recovery.ID {
		t.Errorf("the package does not show its recovery: %+v, %v", pkg.LatestRecovery, err)
	}

	// A second request while this one is open is refused, and adds nothing.
	var statusErr *PackageStatusError
	if _, err := st.RequestRecovery(ctx, "demo", id); !errors.As(err, &statusErr) {
		t.Errorf("second request: err = %v, want a PackageStatusError", err)
	}
	if n := count(t, st, "recovery_requests", "package_id = $1", id); n != 1 {
		t.Errorf("%d recovery requests, want 1", n)
	}
	// Someone else cannot ask for it at all.
	if _, err := st.RequestRecovery(ctx, "someone-else", id); !errors.Is(err, ErrNotFound) {
		t.Errorf("another owner: err = %v, want ErrNotFound", err)
	}
}

func TestClaimingAReadJobReadsNothingAndMovesNothing(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	id := vaulted(t, st)
	recovery, job := readJob(t, st, id)

	if got := packageStatus(t, st, id); got != "recovery_requested" {
		t.Errorf("package status = %s, want recovery_requested", got)
	}
	if n := count(t, st, "recovery_requests", "id = $1 AND status = 'requested' AND error_rate IS NULL", recovery.ID); n != 1 {
		t.Errorf("the request changed at claim time")
	}
	if n := count(t, st, "audit_events", "package_id = $1 AND actor = 'lab' AND action = 'read.claimed'", id); n != 1 {
		t.Errorf("%d read.claimed audit events, want 1", n)
	}
	// There is no design to hand out for a read job (and none left anyway).
	if _, err := st.LabJobDesignKey(ctx, job.ID); !errors.Is(err, ErrNotAWriteJob) {
		t.Errorf("LabJobDesignKey for a read job: err = %v, want ErrNotAWriteJob", err)
	}
	// A read job cannot be reported done without the read.
	if err := st.CompleteLabJob(ctx, job.ID); !errors.Is(err, ErrReadsMissing) {
		t.Errorf("complete without reads: err = %v, want ErrReadsMissing", err)
	}
}

func TestCompletingAReadJobQueuesTheDecode(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	id := vaulted(t, st)
	recovery, job := readJob(t, st, id)

	key := "reads/" + job.ID + ".fasta"
	if err := st.SetLabJobReads(ctx, job.ID, key, &ReadInfo{ErrorRate: 0.01, Seed: 42}); err != nil {
		t.Fatalf("SetLabJobReads failed: %v", err)
	}
	if err := st.CompleteLabJob(ctx, job.ID); err != nil {
		t.Fatalf("CompleteLabJob failed: %v", err)
	}

	// The rate and the seed are on the request, for the customer and for us.
	if n := count(t, st, "recovery_requests", "id = $1 AND error_rate = 0.01 AND read_seed = 42 AND status = 'requested'", recovery.ID); n != 1 {
		t.Errorf("the request does not carry the rate and seed of its read")
	}
	if n := count(t, st, "jobs", "id = $1 AND status = 'done'", job.ID); n != 1 {
		t.Errorf("the read job is not done")
	}
	// One decode job for the worker, tied to the request, pointing at the read.
	if n := count(t, st, "jobs", "package_id = $1 AND kind = 'decode' AND status = 'queued' AND recovery_request_id = $2 AND reads_key = $3", id, recovery.ID, key); n != 1 {
		t.Errorf("%d queued decode jobs, want 1", n)
	}
	// The package waits where it was: the outcome comes from the decode.
	if got := packageStatus(t, st, id); got != "recovery_requested" {
		t.Errorf("package status = %s, want recovery_requested", got)
	}
	if n := count(t, st, "audit_events", "package_id = $1 AND actor = 'lab' AND action = 'recovery.read' AND detail->>'error_rate' = '0.01'", id); n != 1 {
		t.Errorf("%d recovery.read audit events with the rate, want 1", n)
	}
	// Reported twice: still one decode job.
	if err := st.CompleteLabJob(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	if n := count(t, st, "jobs", "package_id = $1 AND kind = 'decode'", id); n != 1 {
		t.Errorf("%d decode jobs after a repeated report, want 1", n)
	}
}

func TestAReadForARecoveryNeedsItsRateAndSeed(t *testing.T) {
	st := newTestStore(t)
	id := vaulted(t, st)
	_, job := readJob(t, st, id)

	if err := st.SetLabJobReads(context.Background(), job.ID, "reads/x", nil); err == nil {
		t.Errorf("a recovery read was recorded without its rate and seed")
	}
}

func TestRejectingAReadReturnsThePackageToVaulted(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	id := vaulted(t, st)
	recovery, job := readJob(t, st, id)

	if err := st.FailLabJob(ctx, job.ID, "The operator refused the read."); err != nil {
		t.Fatalf("FailLabJob failed: %v", err)
	}

	// The package is NOT failed: the DNA is still in the vault.
	pkg, err := st.GetPackage(ctx, "demo", id)
	if err != nil {
		t.Fatal(err)
	}
	if pkg.Status != "vaulted" || pkg.FailureReason != nil {
		t.Errorf("package: status %s, reason %v; want vaulted with no failure", pkg.Status, pkg.FailureReason)
	}
	// The outcome is on the request.
	r := pkg.LatestRecovery
	if r == nil || r.ID != recovery.ID || r.Status != "failed" || r.FailureReason == nil ||
		*r.FailureReason != "The operator refused the read." || r.FinishedAt == nil {
		t.Errorf("recovery = %+v, want failed with the operator's reason and an end time", r)
	}
	if n := count(t, st, "jobs", "id = $1 AND status = 'failed'", job.ID); n != 1 {
		t.Errorf("the read job is not failed")
	}
	if n := count(t, st, "jobs", "package_id = $1 AND kind = 'decode'", id); n != 0 {
		t.Errorf("a decode job was queued for a rejected read")
	}
	if n := count(t, st, "audit_events", "package_id = $1 AND actor = 'lab' AND action = 'recovery.failed'", id); n != 1 {
		t.Errorf("%d recovery.failed audit events, want 1", n)
	}

	// And the customer can simply ask again.
	second, err := st.RequestRecovery(ctx, "demo", id)
	if err != nil || second.ID == recovery.ID {
		t.Errorf("asking again: %+v, %v; want a new request", second, err)
	}
}
