package worker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"reflect"
	"strings"
	"testing"
	"time"

	"dna-vault/api/internal/codec"
	"dna-vault/api/internal/store"
)

// The three objects the platform holds for a written package.
const (
	uploadKey = "uploads/pkg-1"
	designKey = "designs/pkg-1.fasta"
	readsKey  = "reads/job-write-1.fasta"
)

var original = []byte("the encrypted bytes the customer uploaded")

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// verifyJob is a claimed verify job for pkg-1.
func verifyJob(verified bool) store.Job {
	upload, design, reads := uploadKey, designKey, readsKey
	return store.Job{
		ID: "job-verify-1", PackageID: "pkg-1", Kind: "verify", Attempts: 1,
		UploadKey: &upload, DesignKey: &design, ReadsKey: &reads,
		SHA256: sha256Hex(original), Verified: verified,
	}
}

// newVerifyWorker builds a worker with one verify job waiting, the three
// objects in the store, and a codec whose decode gives back the original.
func newVerifyWorker(t *testing.T) (*Worker, *fakeJobs, *fakeObjects, *fakeCodec, *[]string) {
	t.Helper()
	events := &[]string{}
	jobs := &fakeJobs{queue: []store.Job{verifyJob(false)}, events: events}
	objects := &fakeObjects{events: events, objects: map[string][]byte{
		uploadKey: original,
		designKey: []byte(">strand_000001\nACGT\n"),
		readsKey:  []byte(">strand_000001\nACGT\n"),
	}}
	cdc := &fakeCodec{decodesTo: original}
	w := &Worker{
		Jobs: jobs, Objects: objects, Codec: cdc,
		Name: "worker-test", TempDir: t.TempDir(),
		PollEvery: 10 * time.Millisecond, StaleAfter: 5 * time.Minute, MaxAttempts: 3,
		JobTimeout: time.Minute,
	}
	return w, jobs, objects, cdc, events
}

func TestAMatchPurgesAndVaults(t *testing.T) {
	w, jobs, objects, cdc, events := newVerifyWorker(t)

	worked, err := w.RunOnce(context.Background())

	if err != nil || !worked {
		t.Fatalf("RunOnce = %v, %v; want true, nil", worked, err)
	}
	// The codec decoded what the lab read back, not the design we already had.
	if string(cdc.sawInput) != ">strand_000001\nACGT\n" || cdc.decodes != 1 {
		t.Errorf("decode ran %d times on %q, want once on the lab's read", cdc.decodes, cdc.sawInput)
	}
	for _, key := range []string{uploadKey, designKey, readsKey} {
		if objects.has(key) {
			t.Errorf("%s is still in the object store after the purge", key)
		}
	}
	if !reflect.DeepEqual(jobs.vaulted, []string{"pkg-1"}) || len(jobs.verifyFailed) != 0 {
		t.Errorf("vaulted = %v, failed = %v; want pkg-1 vaulted", jobs.vaulted, jobs.verifyFailed)
	}
	// The order is the whole point: the check is RECORDED before anything is
	// deleted, and the package is vaulted only after everything is.
	want := []string{"verified", "deleted " + uploadKey, "deleted " + designKey, "deleted " + readsKey, "vaulted"}
	if !reflect.DeepEqual(*events, want) {
		t.Errorf("order of events:\n got %v\nwant %v", *events, want)
	}
	assertNoTempFiles(t, w, cdc)
}

func TestAMismatchKeepsEveryFile(t *testing.T) {
	w, jobs, objects, cdc, _ := newVerifyWorker(t)
	// The vault gave back a sequence that decodes, but to different bytes.
	cdc.decodesTo = []byte("not what the customer uploaded")

	worked, err := w.RunOnce(context.Background())

	// A failed check is a handled outcome, not an error of the worker.
	if err != nil || !worked {
		t.Fatalf("RunOnce = %v, %v; want true, nil", worked, err)
	}
	if len(objects.deletes) != 0 {
		t.Errorf("Delete was called for %v: a failed check must delete nothing", objects.deletes)
	}
	for _, key := range []string{uploadKey, designKey, readsKey} {
		if !objects.has(key) {
			t.Errorf("%s is gone although the check failed", key)
		}
	}
	if len(jobs.verified) != 0 || len(jobs.vaulted) != 0 {
		t.Errorf("verified = %v, vaulted = %v; want neither", jobs.verified, jobs.vaulted)
	}
	if len(jobs.verifyFailed) != 1 {
		t.Fatalf("%d failures recorded, want 1", len(jobs.verifyFailed))
	}
	got := jobs.verifyFailed[0]
	if got.PackageID != "pkg-1" || got.JobID != "job-verify-1" || got.Reason == "" ||
		!strings.Contains(got.Detail, sha256Hex(original)) {
		t.Errorf("unexpected failure: %+v, want both checksums in the detail", got)
	}
	assertNoTempFiles(t, w, cdc)
}

func TestAReadThatDoesNotDecodeKeepsEveryFile(t *testing.T) {
	w, jobs, objects, cdc, _ := newVerifyWorker(t)
	cdc.err = &codec.Error{ExitCode: 1, Stderr: "codec: error: too many errors in block 3\n"}

	if _, err := w.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce failed: %v", err)
	}

	if len(objects.deletes) != 0 || len(jobs.vaulted) != 0 {
		t.Errorf("deleted %v, vaulted %v; want nothing", objects.deletes, jobs.vaulted)
	}
	if len(jobs.verifyFailed) != 1 || !strings.Contains(jobs.verifyFailed[0].Detail, "too many errors") {
		t.Errorf("failures = %+v, want one with the codec's stderr", jobs.verifyFailed)
	}
}

func TestACrashAfterTheFirstDeleteIsRetriedAndEndsVaulted(t *testing.T) {
	w, jobs, objects, cdc, _ := newVerifyWorker(t)
	// First attempt: the check passes, the first object is deleted, and then
	// the worker loses the object store (or is killed: same state left behind).
	objects.failDelete = 2

	if _, err := w.RunOnce(context.Background()); err == nil {
		t.Fatal("RunOnce succeeded although a delete failed")
	}
	if objects.has(uploadKey) || !objects.has(designKey) || !objects.has(readsKey) {
		t.Fatalf("after the crash: want the upload gone and the two others still there")
	}
	if len(jobs.vaulted) != 0 || len(jobs.verifyFailed) != 0 {
		t.Fatalf("after the crash: vaulted %v, failed %v; want the job simply left claimed", jobs.vaulted, jobs.verifyFailed)
	}

	// The stale-claim rule hands the job out again. The database remembers
	// that the check passed.
	retry := verifyJob(true)
	retry.Attempts = 2
	jobs.queue = append(jobs.queue, retry)
	objects.failDelete = 0

	worked, err := w.RunOnce(context.Background())

	if err != nil || !worked {
		t.Fatalf("the retry: RunOnce = %v, %v; want true, nil", worked, err)
	}
	for _, key := range []string{uploadKey, designKey, readsKey} {
		if objects.has(key) {
			t.Errorf("%s survived the retry", key)
		}
	}
	if !reflect.DeepEqual(jobs.vaulted, []string{"pkg-1"}) {
		t.Errorf("vaulted = %v, want pkg-1 exactly once", jobs.vaulted)
	}
	// The retry did not decode again, and did not need the upload it had
	// already deleted: the recorded check is what it went by.
	if cdc.decodes != 1 {
		t.Errorf("decode ran %d times over both attempts, want 1", cdc.decodes)
	}
}

func TestARetryAfterEveryDeleteStillEndsVaulted(t *testing.T) {
	// The worst moment to die: all three objects deleted, the database not
	// yet told. On the retry there is nothing left to read or delete.
	w, jobs, objects, cdc, _ := newVerifyWorker(t)
	jobs.queue = []store.Job{verifyJob(true)}
	objects.objects = map[string][]byte{}

	worked, err := w.RunOnce(context.Background())

	if err != nil || !worked {
		t.Fatalf("RunOnce = %v, %v; want true, nil", worked, err)
	}
	if !reflect.DeepEqual(jobs.vaulted, []string{"pkg-1"}) {
		t.Errorf("vaulted = %v, want pkg-1", jobs.vaulted)
	}
	if objects.gets != 0 || cdc.decodes != 0 {
		t.Errorf("%d downloads and %d decodes, want none: the read is gone and the check is on record", objects.gets, cdc.decodes)
	}
	if len(objects.deletes) != 3 {
		t.Errorf("Delete was called %d times, want 3 (each one finding nothing)", len(objects.deletes))
	}
}

func TestNothingIsDeletedIfTheCheckCannotBeRecorded(t *testing.T) {
	w, jobs, objects, _, _ := newVerifyWorker(t)
	jobs.markVerifyErr = store.ErrJobLost

	if _, err := w.RunOnce(context.Background()); err == nil {
		t.Fatal("RunOnce succeeded although the check was not recorded")
	}
	if len(objects.deletes) != 0 {
		t.Errorf("deleted %v before the check was on record", objects.deletes)
	}
}
