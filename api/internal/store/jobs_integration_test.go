package store

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// workerKinds are the jobs the codec worker takes. The lab's jobs (write,
// read) are not listed, so the worker never touches them.
var workerKinds = []string{"encode", "verify", "decode"}

// uploadPackages creates n packages; each one comes with a queued encode job.
func uploadPackages(t *testing.T, st *Store, n int) []NewPackage {
	t.Helper()
	var out []NewPackage
	for range n {
		p := newPackage("demo", "file.enc")
		if _, err := st.CreatePackage(context.Background(), p); err != nil {
			t.Fatalf("CreatePackage failed: %v", err)
		}
		out = append(out, p)
	}
	return out
}

// textOf reads one text value from the database.
func textOf(t *testing.T, st *Store, query string, args ...any) string {
	t.Helper()
	var value *string
	if err := st.pool.QueryRow(context.Background(), query, args...).Scan(&value); err != nil {
		t.Fatalf("query failed: %v\n%s", err, query)
	}
	if value == nil {
		return "<null>"
	}
	return *value
}

func TestClaimIsExclusiveWithTwoWorkers(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	const jobs = 30
	uploadPackages(t, st, jobs)

	// Two workers claim at the same time until the queue is empty. Each one
	// records the ids it got.
	//
	// GO: a WaitGroup waits for goroutines to finish; a Mutex lets only one of
	// them at a time touch the shared map.
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		claimed = map[string]string{} // job id -> the worker that got it
	)
	for _, worker := range []string{"worker-a", "worker-b"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				job, err := st.ClaimJob(ctx, worker, workerKinds)
				if errors.Is(err, ErrNoJob) {
					return
				}
				if err != nil {
					t.Errorf("%s: ClaimJob failed: %v", worker, err)
					return
				}
				mu.Lock()
				if other, taken := claimed[job.ID]; taken {
					t.Errorf("job %s was given to both %s and %s", job.ID, other, worker)
				}
				claimed[job.ID] = worker
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	if len(claimed) != jobs {
		t.Errorf("%d jobs were claimed, want %d", len(claimed), jobs)
	}
	if n := count(t, st, "jobs", "status = 'claimed' AND attempts = 1 AND claimed_at IS NOT NULL"); n != jobs {
		t.Errorf("%d jobs are marked claimed with 1 attempt, want %d", n, jobs)
	}
}

func TestOneJobAndEightWorkersGivesItToExactlyOne(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	uploadPackages(t, st, 1)

	// All eight wait on the same starting signal, to arrive together.
	start := make(chan struct{})
	results := make(chan error, 8)
	for range 8 {
		go func() {
			<-start // blocks until the channel is closed
			_, err := st.ClaimJob(ctx, "worker", workerKinds)
			results <- err
		}()
	}
	close(start)

	got, none := 0, 0
	for range 8 {
		switch err := <-results; {
		case err == nil:
			got++
		case errors.Is(err, ErrNoJob):
			none++
		default:
			t.Errorf("ClaimJob failed: %v", err)
		}
	}
	if got != 1 || none != 7 {
		t.Errorf("%d workers got the job and %d got nothing, want 1 and 7", got, none)
	}
}

func TestClaimReturnsTheOldestJobWithWhatTheWorkerNeeds(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	packages := uploadPackages(t, st, 2)
	// Make the second upload the older one.
	if _, err := st.pool.Exec(ctx, "UPDATE jobs SET created_at = created_at - interval '1 hour' WHERE package_id = $1", packages[1].ID); err != nil {
		t.Fatal(err)
	}

	job, err := st.ClaimJob(ctx, "worker-a", workerKinds)
	if err != nil {
		t.Fatalf("ClaimJob failed: %v", err)
	}

	if job.PackageID != packages[1].ID || job.Kind != "encode" || job.Attempts != 1 {
		t.Errorf("unexpected job: %+v, want the older encode job with 1 attempt", job)
	}
	if job.UploadKey == nil || *job.UploadKey != packages[1].UploadKey {
		t.Errorf("upload key = %v, want %s", job.UploadKey, packages[1].UploadKey)
	}
	if by := textOf(t, st, "SELECT claimed_by FROM jobs WHERE id = $1", job.ID); by != "worker-a" {
		t.Errorf("claimed_by = %s, want worker-a", by)
	}
}

func TestClaimIgnoresKindsItWasNotAskedFor(t *testing.T) {
	st := newTestStore(t)
	uploadPackages(t, st, 1) // one encode job

	_, err := st.ClaimJob(context.Background(), "lab", []string{"write", "read"})

	if !errors.Is(err, ErrNoJob) {
		t.Errorf("err = %v, want ErrNoJob: the lab must not get an encode job", err)
	}
}

func TestCompleteEncodeMovesThePackageAndQueuesTheWriteJob(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	p := uploadPackages(t, st, 1)[0]
	job, err := st.ClaimJob(ctx, "worker-a", workerKinds)
	if err != nil {
		t.Fatal(err)
	}

	err = st.CompleteEncode(ctx, EncodeResult{
		JobID: job.ID, PackageID: p.ID, Worker: "worker-a",
		DesignKey: "designs/" + p.ID + ".fasta", StrandCount: 123,
	})
	if err != nil {
		t.Fatalf("CompleteEncode failed: %v", err)
	}

	pkg, err := st.GetPackage(ctx, "demo", p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if pkg.Status != "awaiting_write" || pkg.StrandCount == nil || *pkg.StrandCount != 123 ||
		pkg.DesignKey == nil || *pkg.DesignKey != "designs/"+p.ID+".fasta" {
		t.Errorf("unexpected package after encoding: %+v", pkg)
	}
	if n := count(t, st, "jobs", "id = $1 AND status = 'done' AND finished_at IS NOT NULL", job.ID); n != 1 {
		t.Errorf("the encode job is not marked done")
	}
	if n := count(t, st, "jobs", "package_id = $1 AND kind = 'write' AND status = 'queued'", p.ID); n != 1 {
		t.Errorf("%d queued write jobs, want 1", n)
	}
	// Both moves are recorded, in order: encoded, then awaiting_write.
	for _, action := range []string{"package.encoded", "package.awaiting_write"} {
		if n := count(t, st, "audit_events", "package_id = $1 AND actor = 'worker' AND action = $2", p.ID, action); n != 1 {
			t.Errorf("%d audit events %q, want 1", n, action)
		}
	}
}

func TestCompleteEncodeIsRefusedForAJobTheWorkerNoLongerHolds(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	p := uploadPackages(t, st, 1)[0]
	job, err := st.ClaimJob(ctx, "worker-a", workerKinds)
	if err != nil {
		t.Fatal(err)
	}
	// The job went stale and another worker took it.
	if _, err := st.pool.Exec(ctx, "UPDATE jobs SET claimed_by = 'worker-b' WHERE id = $1", job.ID); err != nil {
		t.Fatal(err)
	}

	err = st.CompleteEncode(ctx, EncodeResult{JobID: job.ID, PackageID: p.ID, Worker: "worker-a", DesignKey: "designs/x", StrandCount: 1})

	if !errors.Is(err, ErrJobLost) {
		t.Fatalf("err = %v, want ErrJobLost", err)
	}
	if status := textOf(t, st, "SELECT status FROM packages WHERE id = $1", p.ID); status != "uploaded" {
		t.Errorf("package status = %s, want uploaded: nothing may change", status)
	}
	if n := count(t, st, "jobs", "kind = 'write'"); n != 0 {
		t.Errorf("a write job was queued by a worker that lost its job")
	}
}

func TestFailEncodeMarksTheJobAndThePackageFailed(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	p := uploadPackages(t, st, 1)[0]
	job, err := st.ClaimJob(ctx, "worker-a", workerKinds)
	if err != nil {
		t.Fatal(err)
	}

	err = st.FailEncode(ctx, EncodeFailure{
		JobID: job.ID, PackageID: p.ID, Worker: "worker-a",
		Reason: "The file could not be encoded.",
		Detail: "codec: error: cannot read /tmp/x: boom",
	})
	if err != nil {
		t.Fatalf("FailEncode failed: %v", err)
	}

	pkg, err := st.GetPackage(ctx, "demo", p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if pkg.Status != "failed" || pkg.FailureReason == nil || *pkg.FailureReason != "The file could not be encoded." {
		t.Errorf("unexpected package: status %s, reason %v", pkg.Status, pkg.FailureReason)
	}
	// The codec's own words are kept on the job, for us, not shown to the customer.
	if reason := textOf(t, st, "SELECT failure_reason FROM jobs WHERE id = $1 AND status = 'failed'", job.ID); reason != "codec: error: cannot read /tmp/x: boom" {
		t.Errorf("job failure_reason = %q, want the codec's stderr", reason)
	}
	if n := count(t, st, "audit_events", "package_id = $1 AND action = 'package.failed' AND detail->>'stderr' LIKE '%boom%'", p.ID); n != 1 {
		t.Errorf("%d audit events for the failure, want 1", n)
	}
	if n := count(t, st, "jobs", "kind = 'write'"); n != 0 {
		t.Errorf("a write job was queued for a failed package")
	}
}

// makeStale pretends a job was claimed ten minutes ago.
func makeStale(t *testing.T, st *Store, jobID string) {
	t.Helper()
	if _, err := st.pool.Exec(context.Background(), "UPDATE jobs SET claimed_at = now() - interval '10 minutes' WHERE id = $1", jobID); err != nil {
		t.Fatal(err)
	}
}

func TestAStaleJobIsRequeued(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	uploadPackages(t, st, 2)
	stale, err := st.ClaimJob(ctx, "worker-that-died", workerKinds)
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := st.ClaimJob(ctx, "worker-alive", workerKinds)
	if err != nil {
		t.Fatal(err)
	}
	makeStale(t, st, stale.ID)

	requeued, failed, err := st.RequeueStaleJobs(ctx, workerKinds, 5*time.Minute, 3)
	if err != nil {
		t.Fatalf("RequeueStaleJobs failed: %v", err)
	}

	if requeued != 1 || failed != 0 {
		t.Errorf("requeued %d and failed %d, want 1 and 0", requeued, failed)
	}
	if n := count(t, st, "jobs", "id = $1 AND status = 'queued' AND claimed_by IS NULL AND claimed_at IS NULL AND attempts = 1", stale.ID); n != 1 {
		t.Errorf("the stale job is not back in the queue with its attempt counted")
	}
	// A job claimed a moment ago is left alone.
	if n := count(t, st, "jobs", "id = $1 AND status = 'claimed' AND claimed_by = 'worker-alive'", fresh.ID); n != 1 {
		t.Errorf("a fresh claim was taken away")
	}
	if n := count(t, st, "audit_events", "action = 'job.requeued'"); n != 1 {
		t.Errorf("%d job.requeued audit events, want 1", n)
	}

	// It can be claimed again, and that is its second attempt.
	again, err := st.ClaimJob(ctx, "worker-alive", workerKinds)
	if err != nil || again.ID != stale.ID || again.Attempts != 2 {
		t.Errorf("second claim = %+v, %v; want the requeued job with 2 attempts", again, err)
	}
}

func TestAJobThatGoesStaleThreeTimesFails(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	p := uploadPackages(t, st, 1)[0]

	// Claim it and let it go stale, three times over.
	for attempt := 1; attempt <= 3; attempt++ {
		job, err := st.ClaimJob(ctx, "worker", workerKinds)
		if err != nil {
			t.Fatalf("attempt %d: ClaimJob failed: %v", attempt, err)
		}
		makeStale(t, st, job.ID)
		requeued, failed, err := st.RequeueStaleJobs(ctx, workerKinds, 5*time.Minute, 3)
		if err != nil {
			t.Fatal(err)
		}
		if attempt < 3 && (requeued != 1 || failed != 0) {
			t.Fatalf("attempt %d: requeued %d, failed %d; want 1, 0", attempt, requeued, failed)
		}
		if attempt == 3 && (requeued != 0 || failed != 1) {
			t.Fatalf("attempt 3: requeued %d, failed %d; want 0, 1", requeued, failed)
		}
	}

	if n := count(t, st, "jobs", "package_id = $1 AND status = 'failed' AND attempts = 3", p.ID); n != 1 {
		t.Errorf("the job is not failed after 3 attempts")
	}
	pkg, err := st.GetPackage(ctx, "demo", p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if pkg.Status != "failed" || pkg.FailureReason == nil {
		t.Errorf("package status = %s, reason = %v; want failed with a reason", pkg.Status, pkg.FailureReason)
	}
	if _, err := st.ClaimJob(ctx, "worker", workerKinds); !errors.Is(err, ErrNoJob) {
		t.Errorf("a failed job could still be claimed: %v", err)
	}
}

func TestStaleRecoveryLeavesTheLabsJobsAlone(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	p := uploadPackages(t, st, 1)[0]
	// A write job the lab claimed long ago: the operator has not decided yet.
	if _, err := st.pool.Exec(ctx, `
		INSERT INTO jobs (package_id, kind, status, claimed_by, claimed_at, attempts)
		VALUES ($1, 'write', 'claimed', 'lab', now() - interval '3 hours', 1)`, p.ID); err != nil {
		t.Fatal(err)
	}

	requeued, failed, err := st.RequeueStaleJobs(ctx, workerKinds, 5*time.Minute, 3)

	if err != nil || requeued != 0 || failed != 0 {
		t.Errorf("requeued %d, failed %d, err %v; want nothing touched", requeued, failed, err)
	}
	if n := count(t, st, "jobs", "kind = 'write' AND status = 'claimed'"); n != 1 {
		t.Errorf("the lab's job was taken away while it waits for the operator")
	}
}
