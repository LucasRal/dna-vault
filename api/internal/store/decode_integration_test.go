package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// decodeJob brings a fresh package to the point where the worker holds the
// decode job of a recovery: vaulted, requested, read by the lab at 1%.
func decodeJob(t *testing.T, st *Store) (packageID string, recovery Recovery, job Job) {
	t.Helper()
	ctx := context.Background()
	packageID = vaulted(t, st)
	recovery, labJob := readJob(t, st, packageID)
	if err := st.SetLabJobReads(ctx, labJob.ID, "reads/"+labJob.ID+".fasta", &ReadInfo{ErrorRate: 0.01, Seed: 42}); err != nil {
		t.Fatalf("SetLabJobReads failed: %v", err)
	}
	if err := st.CompleteLabJob(ctx, labJob.ID); err != nil {
		t.Fatalf("CompleteLabJob failed: %v", err)
	}
	job, err := st.ClaimJob(ctx, "worker-a", []string{"decode"})
	if err != nil {
		t.Fatalf("ClaimJob failed: %v", err)
	}
	if job.Kind != "decode" || job.RecoveryID == nil || *job.RecoveryID != recovery.ID || job.ReadsKey == nil {
		t.Fatalf("claimed %+v, want the decode job of the request with its read", job)
	}
	return packageID, recovery, job
}

// restoredPackage goes one step further: the decode succeeded and the
// restored file stays available for ttl.
func restoredPackage(t *testing.T, st *Store, ttl time.Duration) (packageID string, recovery Recovery, job Job) {
	t.Helper()
	packageID, recovery, job = decodeJob(t, st)
	err := st.CompleteDecode(context.Background(), DecodeResult{
		JobID: job.ID, RecoveryID: recovery.ID, PackageID: packageID, Worker: "worker-a",
		ResultKey: "restored/" + recovery.ID + ".bin", TTL: ttl,
		Report: &DecodeReport{Blocks: 524, CorrectedBytes: 5120, FailedBlocks: 0},
	})
	if err != nil {
		t.Fatalf("CompleteDecode failed: %v", err)
	}
	return packageID, recovery, job
}

func TestASuccessfulDecodeRestoresThePackage(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	id, recovery, job := restoredPackage(t, st, time.Hour)

	if got := packageStatus(t, st, id); got != "restored" {
		t.Errorf("package status = %s, want restored", got)
	}
	if n := count(t, st, "jobs", "id = $1 AND status = 'done'", job.ID); n != 1 {
		t.Errorf("the decode job is not done")
	}
	pkg, err := st.GetPackage(ctx, "demo", id)
	if err != nil {
		t.Fatal(err)
	}
	got := pkg.LatestRecovery
	if got == nil || got.Status != "restored" || got.FinishedAt == nil || got.FailureReason != nil {
		t.Fatalf("latest recovery = %+v, want restored and finished", got)
	}
	// The report and the read's error rate are on the request.
	if got.Report == nil || *got.Report != (DecodeReport{Blocks: 524, CorrectedBytes: 5120, FailedBlocks: 0}) {
		t.Errorf("report = %+v", got.Report)
	}
	if got.ErrorRate == nil || *got.ErrorRate != 0.01 {
		t.Errorf("error rate = %v, want 0.01", got.ErrorRate)
	}
	// Available for an hour, give or take the time this test took.
	if got.ExpiresAt == nil || time.Until(*got.ExpiresAt) < 59*time.Minute || time.Until(*got.ExpiresAt) > 61*time.Minute {
		t.Errorf("expires_at = %v, want about an hour from now", got.ExpiresAt)
	}
	if got.DownloadedAt != nil {
		t.Errorf("downloaded_at = %v before any download", got.DownloadedAt)
	}
	if n := count(t, st, "audit_events", "package_id = $1 AND actor = 'worker' AND action = 'recovery.restored' AND detail->>'error_rate' = '0.01' AND detail->'report'->>'corrected_bytes' = '5120'", id); n != 1 {
		t.Errorf("%d recovery.restored audit events with the rate and report, want 1", n)
	}
	// A worker that lost the job cannot record anything.
	err = st.CompleteDecode(ctx, DecodeResult{JobID: job.ID, RecoveryID: recovery.ID, PackageID: id, Worker: "worker-b", ResultKey: "x", TTL: time.Hour})
	if !errors.Is(err, ErrJobLost) {
		t.Errorf("a second report gave %v, want ErrJobLost", err)
	}
}

func TestAFailedDecodeFailsTheRequestAndReturnsToVaulted(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	id, recovery, job := decodeJob(t, st)

	err := st.FailDecode(ctx, DecodeFailure{
		JobID: job.ID, RecoveryID: recovery.ID, PackageID: id, Worker: "worker-a",
		Reason: "The read had too many errors: 446 of 524 blocks could not be repaired.",
		Detail: "codec: error: too many errors",
		Report: &DecodeReport{Blocks: 524, CorrectedBytes: 1310, FailedBlocks: 446},
	})
	if err != nil {
		t.Fatalf("FailDecode failed: %v", err)
	}

	// Rule 5 in the database: a failed request has no file, and the package
	// is not "failed": the DNA is still in the vault.
	if got := packageStatus(t, st, id); got != "vaulted" {
		t.Errorf("package status = %s, want vaulted", got)
	}
	if n := count(t, st, "packages", "id = $1 AND failure_reason IS NULL", id); n != 1 {
		t.Errorf("the package carries a failure reason")
	}
	if n := count(t, st, "recovery_requests", "id = $1 AND status = 'failed' AND result_key IS NULL AND finished_at IS NOT NULL AND failure_reason LIKE '%446 of 524%' AND report->>'failed_blocks' = '446'", recovery.ID); n != 1 {
		t.Errorf("the request is not failed with its reason and report, and no file")
	}
	if n := count(t, st, "jobs", "id = $1 AND status = 'failed' AND failure_reason = 'codec: error: too many errors'", job.ID); n != 1 {
		t.Errorf("the decode job does not keep the codec's stderr")
	}
	if n := count(t, st, "audit_events", "package_id = $1 AND actor = 'worker' AND action = 'recovery.failed' AND detail->>'step' = 'decode'", id); n != 1 {
		t.Errorf("%d recovery.failed audit events, want 1", n)
	}
	if _, err := st.RestoredFile(ctx, "demo", id); err == nil {
		t.Errorf("a failed recovery has a file to download")
	}
	// The same package can be asked for again.
	if _, err := st.RequestRecovery(ctx, "demo", id); err != nil {
		t.Errorf("a new request after a failed decode was refused: %v", err)
	}
}

func TestTheDatabaseRefusesAFileOnAFailedRequest(t *testing.T) {
	st := newTestStore(t)
	_, recovery, _ := decodeJob(t, st)

	_, err := st.pool.Exec(context.Background(), `
		UPDATE recovery_requests
		SET status = 'failed', failure_reason = 'x', finished_at = now(), result_key = 'restored/x.bin'
		WHERE id = $1`, recovery.ID)

	if err == nil {
		t.Errorf("the database accepted a failed request that points at a file")
	}
}

func TestTheDownloadIsRecordedAndReturnsThePackageToVaulted(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	id, recovery, _ := restoredPackage(t, st, time.Hour)

	file, err := st.RestoredFile(ctx, "demo", id)
	if err != nil {
		t.Fatalf("RestoredFile failed: %v", err)
	}
	if file.RecoveryID != recovery.ID || file.Key != "restored/"+recovery.ID+".bin" || file.FileName == "" || len(file.SHA256) != 64 {
		t.Errorf("unexpected file: %+v", file)
	}
	if _, err := st.RestoredFile(ctx, "someone-else", id); !errors.Is(err, ErrNotFound) {
		t.Errorf("another owner got %v, want ErrNotFound", err)
	}

	if err := st.FinishDownload(ctx, recovery.ID); err != nil {
		t.Fatalf("FinishDownload failed: %v", err)
	}

	if got := packageStatus(t, st, id); got != "vaulted" {
		t.Errorf("package status = %s, want vaulted", got)
	}
	// The request stays "restored": it succeeded. It just has no file any more.
	if n := count(t, st, "recovery_requests", "id = $1 AND status = 'restored' AND result_key IS NULL AND downloaded_at IS NOT NULL", recovery.ID); n != 1 {
		t.Errorf("the request does not show the download")
	}
	if n := count(t, st, "audit_events", "package_id = $1 AND actor = 'customer:demo' AND action = 'recovery.downloaded'", id); n != 1 {
		t.Errorf("%d recovery.downloaded audit events, want 1", n)
	}
	var statusErr *PackageStatusError
	if _, err := st.RestoredFile(ctx, "demo", id); !errors.As(err, &statusErr) || statusErr.Status != "vaulted" {
		t.Errorf("a second download got %v, want a status error (vaulted)", err)
	}
	// Recording twice (two downloads at the same moment) is harmless.
	if err := st.FinishDownload(ctx, recovery.ID); err != nil {
		t.Errorf("a repeated FinishDownload failed: %v", err)
	}
	if n := count(t, st, "audit_events", "package_id = $1 AND action = 'recovery.downloaded'", id); n != 1 {
		t.Errorf("%d recovery.downloaded audit events after a repeat, want 1", n)
	}
}

func TestTheTTLExpiresAnUnclaimedCopy(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	// One restored file still within its hour, one already past its time.
	freshID, _, _ := restoredPackage(t, st, time.Hour)
	id, recovery, _ := restoredPackage(t, st, -time.Second)

	expired, err := st.ExpiredRestores(ctx)
	if err != nil {
		t.Fatalf("ExpiredRestores failed: %v", err)
	}
	if len(expired) != 1 || expired[0].RecoveryID != recovery.ID || expired[0].Key != "restored/"+recovery.ID+".bin" {
		t.Fatalf("expired = %+v, want only the one past its time", expired)
	}
	// Past its time means not downloadable, even before the worker deletes it.
	if _, err := st.RestoredFile(ctx, "demo", id); !errors.Is(err, ErrRestoreGone) {
		t.Errorf("RestoredFile of an expired copy gave %v, want ErrRestoreGone", err)
	}

	if err := st.ExpireRestore(ctx, recovery.ID); err != nil {
		t.Fatalf("ExpireRestore failed: %v", err)
	}

	if got := packageStatus(t, st, id); got != "vaulted" {
		t.Errorf("package status = %s, want vaulted", got)
	}
	if n := count(t, st, "recovery_requests", "id = $1 AND status = 'restored' AND result_key IS NULL AND downloaded_at IS NULL", recovery.ID); n != 1 {
		t.Errorf("the expired request still points at a file, or claims a download")
	}
	if n := count(t, st, "audit_events", "package_id = $1 AND actor = 'worker' AND action = 'recovery.expired'", id); n != 1 {
		t.Errorf("%d recovery.expired audit events, want 1", n)
	}
	if again, _ := st.ExpiredRestores(ctx); len(again) != 0 {
		t.Errorf("still listed as expired: %+v", again)
	}
	if got := packageStatus(t, st, freshID); got != "restored" {
		t.Errorf("the fresh package moved to %s", got)
	}
	// And the customer can ask again.
	if _, err := st.RequestRecovery(ctx, "demo", id); err != nil {
		t.Errorf("a new request after expiry was refused: %v", err)
	}
}

func TestANewRequestEndsTheWaitingDownload(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	id, recovery, _ := restoredPackage(t, st, time.Hour)

	if _, err := st.RequestRecovery(ctx, "demo", id); err != nil {
		t.Fatalf("RequestRecovery of a restored package failed: %v", err)
	}

	// The earlier copy is due for deletion at once, not in an hour.
	expired, err := st.ExpiredRestores(ctx)
	if err != nil || len(expired) != 1 || expired[0].RecoveryID != recovery.ID {
		t.Fatalf("expired = %+v, %v; want the earlier copy", expired, err)
	}
	if err := st.ExpireRestore(ctx, recovery.ID); err != nil {
		t.Fatalf("ExpireRestore failed: %v", err)
	}
	// The package belongs to the new request now; it does not move.
	if got := packageStatus(t, st, id); got != "recovery_requested" {
		t.Errorf("package status = %s, want recovery_requested", got)
	}
}

func TestTheReadOfAFinishedRecoveryIsListedForDeletion(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	_, _, job := decodeJob(t, st)

	// While the decode is under way, the read is needed.
	if keys, err := st.FinishedReads(ctx); err != nil || len(keys) != 0 {
		t.Fatalf("FinishedReads = %v, %v; want none yet", keys, err)
	}
	err := st.FailDecode(ctx, DecodeFailure{
		JobID: job.ID, RecoveryID: *job.RecoveryID, PackageID: job.PackageID, Worker: "worker-a",
		Reason: "too many errors", Detail: "stderr",
	})
	if err != nil {
		t.Fatal(err)
	}

	keys, err := st.FinishedReads(ctx)
	if err != nil || len(keys) != 1 || keys[0] != *job.ReadsKey {
		t.Fatalf("FinishedReads = %v, %v; want the read of the failed recovery", keys, err)
	}
	if err := st.ForgetReads(ctx, keys[0]); err != nil {
		t.Fatalf("ForgetReads failed: %v", err)
	}
	if n := count(t, st, "jobs", "reads_key IS NOT NULL"); n != 0 {
		t.Errorf("%d jobs still point at a read", n)
	}
}

func TestAnAbandonedDecodeFailsTheRequestNotThePackage(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	id, recovery, job := decodeJob(t, st)
	makeStale(t, st, job.ID)

	// One attempt allowed, and it was used.
	requeued, failed, err := st.RequeueStaleJobs(ctx, []string{"encode", "verify", "decode"}, time.Minute, 1)

	if err != nil || requeued != 0 || failed != 1 {
		t.Fatalf("RequeueStaleJobs = %d, %d, %v; want 0, 1, nil", requeued, failed, err)
	}
	if got := packageStatus(t, st, id); got != "vaulted" {
		t.Errorf("package status = %s, want vaulted: the DNA is still in the vault", got)
	}
	if n := count(t, st, "recovery_requests", "id = $1 AND status = 'failed' AND failure_reason IS NOT NULL AND result_key IS NULL", recovery.ID); n != 1 {
		t.Errorf("the request is not failed")
	}
}
