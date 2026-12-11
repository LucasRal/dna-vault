package worker

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"dna-vault/api/internal/codec"
	"dna-vault/api/internal/store"
)

// fakeJobs stands in for the database: a queue of jobs and a record of what
// the worker reported.
type fakeJobs struct {
	queue       []store.Job
	completed   []store.EncodeResult
	failed      []store.EncodeFailure
	requeues    int
	completeErr error

	// The verify job's side.
	verified      []string // package ids recorded as verified
	vaulted       []string // package ids purged and vaulted
	verifyFailed  []store.VerifyFailure
	events        *[]string // a shared log of what happened, in order
	markVerifyErr error

	// Decode jobs and their clean-up.
	restored          []store.DecodeResult
	decodeFailed      []store.DecodeFailure
	completeDecodeErr error
	finishedReads     []string               // reads whose recovery is over
	expired           []store.ExpiredRestore // restored files past their time

	failedDue      []store.FailedPackage // failed packages past their retention
	askedRetention time.Duration
}

func (f *fakeJobs) FailedToPurge(_ context.Context, retention time.Duration) ([]store.FailedPackage, error) {
	f.askedRetention = retention
	return f.failedDue, nil
}

func (f *fakeJobs) PurgeFailed(_ context.Context, packageID string) error {
	f.failedDue = nil
	f.log("purged " + packageID)
	return nil
}

func (f *fakeJobs) CompleteDecode(_ context.Context, r store.DecodeResult) error {
	if f.completeDecodeErr != nil {
		return f.completeDecodeErr
	}
	f.restored = append(f.restored, r)
	f.finishedReads = append(f.finishedReads, "reads/job-read-1.fasta")
	f.log("restored")
	return nil
}

func (f *fakeJobs) FailDecode(_ context.Context, r store.DecodeFailure) error {
	f.decodeFailed = append(f.decodeFailed, r)
	f.finishedReads = append(f.finishedReads, "reads/job-read-1.fasta")
	return nil
}

func (f *fakeJobs) FinishedReads(context.Context) ([]string, error) {
	return f.finishedReads, nil
}

func (f *fakeJobs) ForgetReads(_ context.Context, key string) error {
	f.finishedReads = nil
	return nil
}

func (f *fakeJobs) ExpiredRestores(context.Context) ([]store.ExpiredRestore, error) {
	return f.expired, nil
}

func (f *fakeJobs) ExpireRestore(_ context.Context, recoveryID string) error {
	f.expired = nil
	f.log("expired " + recoveryID)
	return nil
}

func (f *fakeJobs) log(event string) {
	if f.events != nil {
		*f.events = append(*f.events, event)
	}
}

func (f *fakeJobs) MarkVerified(_ context.Context, r store.VerifyResult) error {
	if f.markVerifyErr != nil {
		return f.markVerifyErr
	}
	f.verified = append(f.verified, r.PackageID)
	f.log("verified")
	return nil
}

func (f *fakeJobs) CompleteVerify(_ context.Context, r store.VerifyResult) error {
	f.vaulted = append(f.vaulted, r.PackageID)
	f.log("vaulted")
	return nil
}

func (f *fakeJobs) FailVerify(_ context.Context, r store.VerifyFailure) error {
	f.verifyFailed = append(f.verifyFailed, r)
	return nil
}

func (f *fakeJobs) ClaimJob(_ context.Context, _ string, _ []string) (store.Job, error) {
	if len(f.queue) == 0 {
		return store.Job{}, store.ErrNoJob
	}
	job := f.queue[0]
	f.queue = f.queue[1:]
	return job, nil
}

func (f *fakeJobs) CompleteEncode(_ context.Context, r store.EncodeResult) error {
	if f.completeErr != nil {
		return f.completeErr
	}
	f.completed = append(f.completed, r)
	return nil
}

func (f *fakeJobs) FailEncode(_ context.Context, r store.EncodeFailure) error {
	f.failed = append(f.failed, r)
	return nil
}

func (f *fakeJobs) RequeueStaleJobs(context.Context, []string, time.Duration, int) (int, int, error) {
	f.requeues++
	return 0, 0, nil
}

// fakeObjects stands in for the object store. The mutex makes it safe to use
// from the worker's goroutine and the test's at the same time.
type fakeObjects struct {
	mu      sync.Mutex
	objects map[string][]byte
	getErr  error

	gets       int       // how many objects were opened
	puts       []string  // every key Put was called with, in order
	deletes    []string  // every key Delete was called with, in order
	failDelete int       // when 2, the 2nd Delete call fails (0: never)
	events     *[]string // a shared log of what happened, in order
}

// objectsSnapshot returns the keys currently stored.
func (f *fakeObjects) objectsSnapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var keys []string
	for key := range f.objects {
		keys = append(keys, key)
	}
	return keys
}

// has reports whether an object is stored under key.
func (f *fakeObjects) has(key string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, found := f.objects[key]
	return found
}

func (f *fakeObjects) Get(_ context.Context, key string) (io.ReadCloser, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gets++
	if f.getErr != nil {
		return nil, f.getErr
	}
	data, found := f.objects[key]
	if !found {
		return nil, errors.New("no such object: " + key)
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func (f *fakeObjects) Put(_ context.Context, key string, body io.Reader) error {
	data, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.objects[key] = data
	f.puts = append(f.puts, key)
	return nil
}

func (f *fakeObjects) Delete(_ context.Context, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletes = append(f.deletes, key)
	if f.failDelete == len(f.deletes) {
		return errors.New("the object store stopped answering")
	}
	// Like the real store: deleting what is not there is not an error.
	delete(f.objects, key)
	if f.events != nil {
		*f.events = append(*f.events, "deleted "+key)
	}
	return nil
}

// fakeCodec stands in for the Rust program. It remembers the folder it was
// asked to work in, so tests can check that the folder is gone afterwards.
type fakeCodec struct {
	err      error
	sawInput []byte
	workDir  string

	decodes   int    // how many times Decode ran
	decodesTo []byte // what Decode writes as the recovered file
	report    *codec.Report
}

func (f *fakeCodec) DecodeWithReport(ctx context.Context, in, out string) (*codec.Report, error) {
	return f.report, f.Decode(ctx, in, out)
}

func (f *fakeCodec) Decode(_ context.Context, in, out string) error {
	f.decodes++
	f.workDir = filepath.Dir(in)
	data, err := os.ReadFile(in)
	if err != nil {
		return err
	}
	f.sawInput = data
	if f.err != nil {
		return f.err
	}
	return os.WriteFile(out, f.decodesTo, 0o600)
}

func (f *fakeCodec) Encode(_ context.Context, in, out string) error {
	f.workDir = filepath.Dir(in)
	data, err := os.ReadFile(in)
	if err != nil {
		return err
	}
	f.sawInput = data
	if f.err != nil {
		return f.err
	}
	return os.WriteFile(out, []byte(">strand_000001\nACGT\n>strand_000002\nTTGA\n>strand_000003\nCC\n"), 0o600)
}

func encodeJob(packageID string) store.Job {
	key := "uploads/" + packageID
	return store.Job{ID: "job-" + packageID, PackageID: packageID, Kind: "encode", Attempts: 1, UploadKey: &key}
}

// newWorker builds a worker around the fakes, with one upload in the store
// and one encode job in the queue.
func newWorker(t *testing.T) (*Worker, *fakeJobs, *fakeObjects, *fakeCodec) {
	t.Helper()
	jobs := &fakeJobs{queue: []store.Job{encodeJob("pkg-1")}}
	objects := &fakeObjects{objects: map[string][]byte{"uploads/pkg-1": []byte("encrypted bytes")}}
	cdc := &fakeCodec{}
	w := &Worker{
		Jobs: jobs, Objects: objects, Codec: cdc,
		Name: "worker-test", TempDir: t.TempDir(),
		PollEvery: 10 * time.Millisecond, StaleAfter: 5 * time.Minute, MaxAttempts: 3,
		JobTimeout: time.Minute,
	}
	return w, jobs, objects, cdc
}

// assertNoTempFiles checks that the worker left nothing in its temp folder.
func assertNoTempFiles(t *testing.T, w *Worker, cdc *fakeCodec) {
	t.Helper()
	entries, err := os.ReadDir(w.TempDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("%d entries left in the temp folder, want 0", len(entries))
	}
	if cdc.workDir != "" {
		if _, err := os.Stat(cdc.workDir); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the job folder %s still exists", cdc.workDir)
		}
	}
}

func TestEncodeJobProducesTheDesignAndReportsIt(t *testing.T) {
	w, jobs, objects, cdc := newWorker(t)

	worked, err := w.RunOnce(context.Background())

	if err != nil || !worked {
		t.Fatalf("RunOnce = %v, %v; want true, nil", worked, err)
	}
	if string(cdc.sawInput) != "encrypted bytes" {
		t.Errorf("the codec was given %q, want the uploaded bytes", cdc.sawInput)
	}
	design, stored := objects.objects["designs/pkg-1.fasta"]
	if !stored || !strings.HasPrefix(string(design), ">strand_000001\nACGT\n") {
		t.Errorf("the design was not stored under designs/pkg-1.fasta: %q", design)
	}
	if len(jobs.completed) != 1 || len(jobs.failed) != 0 {
		t.Fatalf("%d completed and %d failed, want 1 and 0", len(jobs.completed), len(jobs.failed))
	}
	got := jobs.completed[0]
	if got.JobID != "job-pkg-1" || got.PackageID != "pkg-1" || got.Worker != "worker-test" ||
		got.DesignKey != "designs/pkg-1.fasta" || got.StrandCount != 3 {
		t.Errorf("unexpected result: %+v", got)
	}
	assertNoTempFiles(t, w, cdc)
}

func TestCodecFailureMarksThePackageFailedWithItsStderr(t *testing.T) {
	w, jobs, objects, cdc := newWorker(t)
	cdc.err = &codec.Error{ExitCode: 1, Stderr: "codec: error: cannot read input: boom\n"}

	worked, err := w.RunOnce(context.Background())

	// A codec failure is a handled outcome, not an error of the worker.
	if err != nil || !worked {
		t.Fatalf("RunOnce = %v, %v; want true, nil", worked, err)
	}
	if len(jobs.failed) != 1 || len(jobs.completed) != 0 {
		t.Fatalf("%d failed and %d completed, want 1 and 0", len(jobs.failed), len(jobs.completed))
	}
	got := jobs.failed[0]
	if got.JobID != "job-pkg-1" || got.PackageID != "pkg-1" || got.Worker != "worker-test" {
		t.Errorf("unexpected failure: %+v", got)
	}
	if !strings.Contains(got.Detail, "boom") {
		t.Errorf("the codec's stderr was not saved: %q", got.Detail)
	}
	if got.Reason == "" || strings.Contains(got.Reason, "boom") {
		t.Errorf("the customer-facing reason must be set and must not quote stderr: %q", got.Reason)
	}
	if objects.has("designs/pkg-1.fasta") {
		t.Errorf("a design was stored although the codec failed")
	}
	assertNoTempFiles(t, w, cdc)
}

func TestACodecTimeoutAlsoFailsThePackage(t *testing.T) {
	w, jobs, _, cdc := newWorker(t)
	cdc.err = &codec.Error{ExitCode: -1, TimedOut: true}

	if _, err := w.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce failed: %v", err)
	}

	if len(jobs.failed) != 1 || !strings.Contains(jobs.failed[0].Detail, "timed out") {
		t.Errorf("failures = %+v, want one that says it timed out", jobs.failed)
	}
}

func TestAnInfrastructureErrorLeavesTheJobForARetry(t *testing.T) {
	w, jobs, objects, cdc := newWorker(t)
	objects.getErr = errors.New("the object store is down")

	worked, err := w.RunOnce(context.Background())

	// Not the file's fault: nothing is marked failed. The job stays claimed
	// and the stale-claim rule will hand it out again.
	if err == nil || !worked {
		t.Fatalf("RunOnce = %v, %v; want true and an error", worked, err)
	}
	if len(jobs.failed) != 0 || len(jobs.completed) != 0 {
		t.Errorf("%d failed and %d completed, want 0 and 0", len(jobs.failed), len(jobs.completed))
	}
	assertNoTempFiles(t, w, cdc)
}

func TestADesignWhoseJobWasLostIsDeleted(t *testing.T) {
	w, jobs, objects, cdc := newWorker(t)
	jobs.completeErr = store.ErrJobLost

	if _, err := w.RunOnce(context.Background()); err == nil {
		t.Fatal("RunOnce succeeded although the job was lost")
	}

	if objects.has("designs/pkg-1.fasta") {
		t.Errorf("the design of a lost job was left in the object store")
	}
	assertNoTempFiles(t, w, cdc)
}

func TestRunOnceWithAnEmptyQueueDoesNothing(t *testing.T) {
	w, jobs, _, _ := newWorker(t)
	jobs.queue = nil

	worked, err := w.RunOnce(context.Background())

	if worked || err != nil {
		t.Errorf("RunOnce = %v, %v; want false, nil", worked, err)
	}
}

func TestRunDrainsTheQueueAndStopsWhenCancelled(t *testing.T) {
	w, jobs, objects, _ := newWorker(t)
	jobs.queue = append(jobs.queue, encodeJob("pkg-2"))
	objects.objects["uploads/pkg-2"] = []byte("more encrypted bytes")

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()

	// Wait until both jobs are done, then ask the worker to stop.
	deadline := time.After(5 * time.Second)
	for len(objects.objectsSnapshot()) < 4 {
		select {
		case <-deadline:
			t.Fatal("the worker did not finish both jobs in 5 seconds")
		case <-time.After(5 * time.Millisecond):
		}
	}
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run returned %v, want nil after a requested stop", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return within 2 seconds of being cancelled")
	}
	if jobs.requeues == 0 {
		t.Errorf("Run never looked for stale jobs")
	}
}
