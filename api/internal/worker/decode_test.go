package worker

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"dna-vault/api/internal/codec"
	"dna-vault/api/internal/store"
)

// What a decode job works with: the lab's noisy read comes in, and on success
// the restored file goes out under the recovery request's id.
const (
	noisyReadKey = "reads/job-read-1.fasta"
	restoredKey  = "restored/rec-1.bin"
)

// decodeJob is a claimed decode job for the recovery request rec-1 of pkg-1.
func decodeJob() store.Job {
	reads, recovery := noisyReadKey, "rec-1"
	return store.Job{
		ID: "job-decode-1", PackageID: "pkg-1", Kind: "decode", Attempts: 1,
		ReadsKey: &reads, RecoveryID: &recovery, SHA256: sha256Hex(original),
	}
}

// newDecodeWorker builds a worker with one decode job waiting, the lab's read
// in the store, and a codec that repairs it back to the original.
func newDecodeWorker(t *testing.T) (*Worker, *fakeJobs, *fakeObjects, *fakeCodec, *[]string) {
	t.Helper()
	events := &[]string{}
	jobs := &fakeJobs{queue: []store.Job{decodeJob()}, events: events}
	objects := &fakeObjects{events: events, objects: map[string][]byte{
		noisyReadKey: []byte(">strand_000001\nACGA\n"),
	}}
	cdc := &fakeCodec{decodesTo: original, report: &codec.Report{Blocks: 524, CorrectedBytes: 5120, FailedBlocks: 0}}
	w := &Worker{
		Jobs: jobs, Objects: objects, Codec: cdc,
		Name: "worker-test", TempDir: t.TempDir(),
		PollEvery: 10 * time.Millisecond, StaleAfter: 5 * time.Minute, MaxAttempts: 3,
		JobTimeout: time.Minute, RestoreTTL: time.Hour,
	}
	return w, jobs, objects, cdc, events
}

func TestSuccessDeliversTheExactBytes(t *testing.T) {
	w, jobs, objects, cdc, events := newDecodeWorker(t)

	worked, err := w.RunOnce(context.Background())

	if err != nil || !worked {
		t.Fatalf("RunOnce = %v, %v; want true, nil", worked, err)
	}
	// The restored file is byte for byte what the customer uploaded.
	objects.mu.Lock()
	stored, found := objects.objects[restoredKey]
	objects.mu.Unlock()
	if !found || string(stored) != string(original) {
		t.Fatalf("restored file = %q (found: %v), want the original bytes", stored, found)
	}
	if len(jobs.restored) != 1 || len(jobs.decodeFailed) != 0 {
		t.Fatalf("restored = %+v, failed = %+v; want one restore", jobs.restored, jobs.decodeFailed)
	}
	got := jobs.restored[0]
	want := store.DecodeResult{
		JobID: "job-decode-1", RecoveryID: "rec-1", PackageID: "pkg-1", Worker: "worker-test",
		ResultKey: restoredKey, TTL: time.Hour,
		Report: &store.DecodeReport{Blocks: 524, CorrectedBytes: 5120, FailedBlocks: 0},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("recorded:\n got %+v\nwant %+v", got, want)
	}
	// The read is deleted, and only after the outcome is recorded.
	if objects.has(noisyReadKey) {
		t.Errorf("the lab's read is still in the object store")
	}
	if !reflect.DeepEqual(*events, []string{"restored", "deleted " + noisyReadKey}) {
		t.Errorf("order of events: %v", *events)
	}
	assertNoTempFiles(t, w, cdc)
}

func TestAChecksumMismatchDeliversNothing(t *testing.T) {
	w, jobs, objects, cdc, _ := newDecodeWorker(t)
	// The codec was satisfied, but these are not the customer's bytes.
	cdc.decodesTo = []byte("valid for the codec, wrong for the customer")

	worked, err := w.RunOnce(context.Background())

	if err != nil || !worked {
		t.Fatalf("RunOnce = %v, %v; want true, nil", worked, err)
	}
	// Nothing was ever stored for download: not the wrong bytes, not anything.
	if len(objects.puts) != 0 {
		t.Errorf("Put was called for %v: a mismatch must store nothing", objects.puts)
	}
	if len(jobs.restored) != 0 {
		t.Fatalf("the request was recorded as restored: %+v", jobs.restored)
	}
	if len(jobs.decodeFailed) != 1 {
		t.Fatalf("%d failures recorded, want 1", len(jobs.decodeFailed))
	}
	got := jobs.decodeFailed[0]
	if got.RecoveryID != "rec-1" || !strings.Contains(got.Reason, "checksum") ||
		!strings.Contains(got.Detail, sha256Hex(original)) || got.Report == nil {
		t.Errorf("unexpected failure: %+v, want the checksums in the detail and the report kept", got)
	}
	if objects.has(noisyReadKey) {
		t.Errorf("the lab's read is still in the object store")
	}
	assertNoTempFiles(t, w, cdc)
}

func TestADecodeFailureDeliversNothing(t *testing.T) {
	w, jobs, objects, cdc, _ := newDecodeWorker(t)
	cdc.err = &codec.Error{ExitCode: 1, Stderr: "codec: error: cannot decode: too many errors\n"}
	cdc.report = &codec.Report{Blocks: 524, CorrectedBytes: 1310, FailedBlocks: 446}

	worked, err := w.RunOnce(context.Background())

	// A read that cannot be repaired is an outcome to record, not a crash.
	if err != nil || !worked {
		t.Fatalf("RunOnce = %v, %v; want true, nil", worked, err)
	}
	if len(objects.puts) != 0 || len(jobs.restored) != 0 {
		t.Fatalf("stored %v, restored %+v; want nothing", objects.puts, jobs.restored)
	}
	if len(jobs.decodeFailed) != 1 {
		t.Fatalf("%d failures recorded, want 1", len(jobs.decodeFailed))
	}
	got := jobs.decodeFailed[0]
	// The customer's reason is clear and has numbers; ours has the stderr.
	if !strings.Contains(got.Reason, "446 of 524") {
		t.Errorf("reason = %q, want it to say 446 of 524 blocks", got.Reason)
	}
	if !strings.Contains(got.Detail, "too many errors") {
		t.Errorf("detail = %q, want the codec's stderr", got.Detail)
	}
	if !reflect.DeepEqual(got.Report, &store.DecodeReport{Blocks: 524, CorrectedBytes: 1310, FailedBlocks: 446}) {
		t.Errorf("report = %+v", got.Report)
	}
	if objects.has(noisyReadKey) {
		t.Errorf("the lab's read is still in the object store")
	}
	assertNoTempFiles(t, w, cdc)
}

func TestACodecThatCouldNotRunDecidesNothing(t *testing.T) {
	w, jobs, objects, cdc, _ := newDecodeWorker(t)
	// Not the codec saying no: the program is missing. Our problem.
	cdc.err = errors.New("run codec: executable file not found")

	_, err := w.RunOnce(context.Background())

	if err == nil {
		t.Fatalf("RunOnce succeeded although the codec did not run")
	}
	// No outcome either way, and the read is kept for the next attempt.
	if len(jobs.restored) != 0 || len(jobs.decodeFailed) != 0 || len(objects.puts) != 0 {
		t.Errorf("restored %v, failed %v, stored %v; want nothing decided", jobs.restored, jobs.decodeFailed, objects.puts)
	}
	if !objects.has(noisyReadKey) {
		t.Errorf("the read was deleted although nothing was decided")
	}
}

func TestARestoreThatCannotBeRecordedLeavesNoCopy(t *testing.T) {
	w, jobs, objects, _, _ := newDecodeWorker(t)
	jobs.completeDecodeErr = store.ErrJobLost

	_, err := w.RunOnce(context.Background())

	if !errors.Is(err, store.ErrJobLost) {
		t.Fatalf("RunOnce error = %v, want ErrJobLost", err)
	}
	// A restored file that no row points at would never be deleted.
	if objects.has(restoredKey) {
		t.Errorf("an orphan restored file was left in the object store")
	}
	// The read stays: the job will be tried again.
	if !objects.has(noisyReadKey) {
		t.Errorf("the read was deleted although the outcome was not recorded")
	}
}

func TestTheTTLDeletesAnUnclaimedCopy(t *testing.T) {
	w, jobs, objects, _, events := newDecodeWorker(t)
	jobs.queue = nil
	// A restored file the customer never came for, past its time.
	objects.objects = map[string][]byte{restoredKey: original}
	jobs.expired = []store.ExpiredRestore{{RecoveryID: "rec-1", Key: restoredKey}}

	w.tick(context.Background())

	if objects.has(restoredKey) {
		t.Errorf("the expired copy is still in the object store")
	}
	// Deleted first, recorded after: the database never says "gone" early.
	if !reflect.DeepEqual(*events, []string{"deleted " + restoredKey, "expired rec-1"}) {
		t.Errorf("order of events: %v", *events)
	}
}

func TestAnExpiredCopyThatCannotBeDeletedIsNotRecordedAsGone(t *testing.T) {
	w, jobs, objects, _, events := newDecodeWorker(t)
	jobs.queue = nil
	objects.objects = map[string][]byte{restoredKey: original}
	jobs.expired = []store.ExpiredRestore{{RecoveryID: "rec-1", Key: restoredKey}}
	objects.failDelete = 1

	w.tick(context.Background())

	if len(*events) != 0 {
		t.Errorf("events = %v, want none: the next tick tries again", *events)
	}
}
