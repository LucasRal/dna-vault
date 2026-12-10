package store

import (
	"context"
	"errors"
	"testing"
)

// awaitingWrite brings a fresh package to awaiting_write, the way the codec
// worker does, and returns its id. A write job is then queued for the lab.
func awaitingWrite(t *testing.T, st *Store) string {
	t.Helper()
	ctx := context.Background()
	p := uploadPackages(t, st, 1)[0]
	job, err := st.ClaimJob(ctx, "worker", []string{"encode"})
	if err != nil {
		t.Fatalf("ClaimJob failed: %v", err)
	}
	err = st.CompleteEncode(ctx, EncodeResult{
		JobID: job.ID, PackageID: job.PackageID, Worker: "worker",
		DesignKey: "designs/" + job.PackageID + ".fasta", StrandCount: 77,
	})
	if err != nil {
		t.Fatalf("CompleteEncode failed: %v", err)
	}
	if job.PackageID != p.ID {
		t.Fatalf("the worker got another package's job")
	}
	return p.ID
}

func packageStatus(t *testing.T, st *Store, id string) string {
	t.Helper()
	return textOf(t, st, "SELECT status FROM packages WHERE id = $1", id)
}

func TestClaimingAWriteJobMovesNothing(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	id := awaitingWrite(t, st)

	job, err := st.ClaimLabJob(ctx)
	if err != nil {
		t.Fatalf("ClaimLabJob failed: %v", err)
	}

	if job.Kind != "write" || job.PackageID != id || job.StrandCount != 77 || job.ClaimedAt.IsZero() || job.CreatedAt.IsZero() {
		t.Errorf("unexpected job: %+v", job)
	}
	// Claiming is not approval: the package waits exactly where it was.
	if got := packageStatus(t, st, id); got != "awaiting_write" {
		t.Errorf("package status = %s, want awaiting_write", got)
	}
	if n := count(t, st, "jobs", "id = $1 AND status = 'claimed' AND claimed_by = 'lab'", job.ID); n != 1 {
		t.Errorf("the job is not marked as claimed by the lab")
	}
	if n := count(t, st, "audit_events", "package_id = $1 AND actor = 'lab' AND action = 'write.claimed'", id); n != 1 {
		t.Errorf("%d write.claimed audit events, want 1", n)
	}
	// One job, one claim.
	if _, err := st.ClaimLabJob(ctx); !errors.Is(err, ErrNoJob) {
		t.Errorf("second claim: err = %v, want ErrNoJob", err)
	}
}

func TestTheLabIsNeverGivenTheWorkersJobs(t *testing.T) {
	st := newTestStore(t)
	uploadPackages(t, st, 1) // one queued ENCODE job

	if _, err := st.ClaimLabJob(context.Background()); !errors.Is(err, ErrNoJob) {
		t.Errorf("err = %v, want ErrNoJob: an encode job is not for the lab", err)
	}
}

func TestDesignKeyOnlyForAJobTheLabHolds(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	id := awaitingWrite(t, st)
	writeJob := textOf(t, st, "SELECT id::text FROM jobs WHERE package_id = $1 AND kind = 'write'", id)
	encodeJob := textOf(t, st, "SELECT id::text FROM jobs WHERE package_id = $1 AND kind = 'encode'", id)

	// Queued, not claimed: refused, with the status in the error.
	var statusErr *JobStatusError
	if _, err := st.LabJobDesignKey(ctx, writeJob); !errors.As(err, &statusErr) || statusErr.Status != "queued" {
		t.Errorf("before the claim: err = %v, want a JobStatusError for queued", err)
	}
	// The worker's job does not exist as far as the lab is concerned.
	if _, err := st.LabJobDesignKey(ctx, encodeJob); !errors.Is(err, ErrNotFound) {
		t.Errorf("an encode job: err = %v, want ErrNotFound", err)
	}
	if _, err := st.LabJobDesignKey(ctx, "99999999-9999-4999-8999-999999999999"); !errors.Is(err, ErrNotFound) {
		t.Errorf("an unknown job: err = %v, want ErrNotFound", err)
	}

	if _, err := st.ClaimLabJob(ctx); err != nil {
		t.Fatal(err)
	}
	key, err := st.LabJobDesignKey(ctx, writeJob)
	if err != nil || key != "designs/"+id+".fasta" {
		t.Errorf("after the claim: key = %q, err = %v", key, err)
	}
	if n := count(t, st, "audit_events", "package_id = $1 AND actor = 'lab' AND action = 'design.fetched'", id); n != 1 {
		t.Errorf("%d design.fetched audit events, want 1", n)
	}
}

func TestCompletingTheWriteJobMovesThePackageToWritten(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	id := awaitingWrite(t, st)
	job, err := st.ClaimLabJob(ctx)
	if err != nil {
		t.Fatal(err)
	}

	if err := st.SetLabJobReads(ctx, job.ID, "reads/"+job.ID+".fasta", nil); err != nil {
		t.Fatalf("SetLabJobReads failed: %v", err)
	}
	if err := st.CompleteLabJob(ctx, job.ID); err != nil {
		t.Fatalf("CompleteLabJob failed: %v", err)
	}

	if got := packageStatus(t, st, id); got != "written" {
		t.Errorf("package status = %s, want written", got)
	}
	if n := count(t, st, "jobs", "id = $1 AND status = 'done' AND finished_at IS NOT NULL", job.ID); n != 1 {
		t.Errorf("the write job is not done")
	}
	if n := count(t, st, "audit_events", "package_id = $1 AND actor = 'lab' AND action = 'package.written'", id); n != 1 {
		t.Errorf("%d package.written audit events, want 1", n)
	}

	// The lab may not have received our answer and report again: accepted,
	// and nothing is recorded twice.
	if err := st.CompleteLabJob(ctx, job.ID); err != nil {
		t.Errorf("reporting done a second time: %v, want nil", err)
	}
	if n := count(t, st, "audit_events", "package_id = $1 AND action = 'package.written'", id); n != 1 {
		t.Errorf("%d package.written audit events after the repeat, want 1", n)
	}
	// But a done job cannot be turned into a failed one.
	var statusErr *JobStatusError
	if err := st.FailLabJob(ctx, job.ID, "changed my mind"); !errors.As(err, &statusErr) {
		t.Errorf("failing a done job: err = %v, want a JobStatusError", err)
	}
	if got := packageStatus(t, st, id); got != "written" {
		t.Errorf("package status = %s after the refused failure, want written", got)
	}
}

func TestACompleteWithoutAClaimIsRefused(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	id := awaitingWrite(t, st)
	writeJob := textOf(t, st, "SELECT id::text FROM jobs WHERE package_id = $1 AND kind = 'write'", id)

	var statusErr *JobStatusError
	if err := st.CompleteLabJob(ctx, writeJob); !errors.As(err, &statusErr) {
		t.Fatalf("err = %v, want a JobStatusError", err)
	}
	if got := packageStatus(t, st, id); got != "awaiting_write" {
		t.Errorf("package status = %s, want awaiting_write: nothing may change", got)
	}
}

func TestRejectingFailsTheJobAndThePackageWithTheReason(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	id := awaitingWrite(t, st)
	job, err := st.ClaimLabJob(ctx)
	if err != nil {
		t.Fatal(err)
	}

	if err := st.FailLabJob(ctx, job.ID, "The operator refused the write."); err != nil {
		t.Fatalf("FailLabJob failed: %v", err)
	}

	pkg, err := st.GetPackage(ctx, "demo", id)
	if err != nil {
		t.Fatal(err)
	}
	if pkg.Status != "failed" || pkg.FailureReason == nil || *pkg.FailureReason != "The operator refused the write." {
		t.Errorf("package: status %s, reason %v; want failed with the operator's reason", pkg.Status, pkg.FailureReason)
	}
	if reason := textOf(t, st, "SELECT failure_reason FROM jobs WHERE id = $1 AND status = 'failed'", job.ID); reason != "The operator refused the write." {
		t.Errorf("job failure_reason = %q", reason)
	}
	if n := count(t, st, "audit_events", "package_id = $1 AND actor = 'lab' AND action = 'package.failed' AND detail->>'step' = 'write'", id); n != 1 {
		t.Errorf("%d package.failed audit events from the lab, want 1", n)
	}
}

func TestReadsAreRecordedOnlyForAJobTheLabHolds(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	id := awaitingWrite(t, st)
	writeJob := textOf(t, st, "SELECT id::text FROM jobs WHERE package_id = $1 AND kind = 'write'", id)

	// Before the claim: refused, both the check and the recording.
	var statusErr *JobStatusError
	if _, err := st.LabJobKind(ctx, writeJob); !errors.As(err, &statusErr) {
		t.Errorf("LabJobKind before the claim: err = %v, want a JobStatusError", err)
	}
	if err := st.SetLabJobReads(ctx, writeJob, "reads/x", nil); !errors.As(err, &statusErr) {
		t.Errorf("SetLabJobReads before the claim: err = %v, want a JobStatusError", err)
	}

	if _, err := st.ClaimLabJob(ctx); err != nil {
		t.Fatal(err)
	}
	if kind, err := st.LabJobKind(ctx, writeJob); err != nil || kind != "write" {
		t.Errorf("LabJobKind after the claim: %q, %v; want write", kind, err)
	}
	// Sending twice replaces: one key, and the package has not moved.
	for range 2 {
		if err := st.SetLabJobReads(ctx, writeJob, "reads/"+writeJob+".fasta", nil); err != nil {
			t.Fatalf("SetLabJobReads failed: %v", err)
		}
	}
	if key := textOf(t, st, "SELECT reads_key FROM jobs WHERE id = $1", writeJob); key != "reads/"+writeJob+".fasta" {
		t.Errorf("reads_key = %q", key)
	}
	if got := packageStatus(t, st, id); got != "awaiting_write" {
		t.Errorf("package status = %s, want awaiting_write", got)
	}
	if n := count(t, st, "audit_events", "package_id = $1 AND actor = 'lab' AND action = 'reads.received'", id); n != 2 {
		t.Errorf("%d reads.received audit events, want 2", n)
	}
}

func TestCompleteWithoutTheReadsIsRefused(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	id := awaitingWrite(t, st)
	job, err := st.ClaimLabJob(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// "Done" with nothing to check it against is not accepted.
	if err := st.CompleteLabJob(ctx, job.ID); !errors.Is(err, ErrReadsMissing) {
		t.Fatalf("err = %v, want ErrReadsMissing", err)
	}
	if got := packageStatus(t, st, id); got != "awaiting_write" {
		t.Errorf("package status = %s, want awaiting_write", got)
	}
	if n := count(t, st, "jobs", "package_id = $1 AND kind = 'verify'", id); n != 0 {
		t.Errorf("a verify job was queued without reads")
	}
}

func TestCompleteQueuesTheVerification(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	id := written(t, st)

	// One verify job, carrying where the read is.
	if n := count(t, st, "jobs", "package_id = $1 AND kind = 'verify' AND status = 'queued' AND reads_key LIKE 'reads/%'", id); n != 1 {
		t.Errorf("%d queued verify jobs with the reads key, want 1", n)
	}
	// Reporting done again does not queue a second one.
	writeJob := textOf(t, st, "SELECT id::text FROM jobs WHERE package_id = $1 AND kind = 'write'", id)
	if err := st.CompleteLabJob(ctx, writeJob); err != nil {
		t.Fatal(err)
	}
	if n := count(t, st, "jobs", "package_id = $1 AND kind = 'verify'", id); n != 1 {
		t.Errorf("%d verify jobs after a repeated report, want 1", n)
	}
}
