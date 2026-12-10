package station

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"dna-vault/lab/internal/platform"
	"dna-vault/lab/internal/vault"
)

const (
	jobID     = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	packageID = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	design    = ">strand_000001\nACGTACGT\n>strand_000002\nTTGACCA\n"
)

// fakePlatform stands in for the platform's API. It hands out the jobs in
// its queue and records every call the lab makes.
type fakePlatform struct {
	mu          sync.Mutex
	queue       []platform.Job
	designs     map[string]string // job id -> FASTA text
	designCalls int
	completed   []string
	failed      map[string]string // job id -> reason
	designErr   error
	completeErr error
	readsErr    error
	readInfo    *platform.ReadInfo // the rate and seed sent with the last read
	reads       map[string]string  // job id -> the read-back the lab sent
	events      []string           // what the lab told the platform, in order

	// When set, Design waits on this channel: a way to hold an approval
	// half-way and see what a second click does.
	holdDesign chan struct{}
	// Called inside Complete, to look at the world at that exact moment.
	onComplete func()
}

func (f *fakePlatform) Claim(context.Context) (platform.Job, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.queue) == 0 {
		return platform.Job{}, false, nil
	}
	job := f.queue[0]
	f.queue = f.queue[1:]
	return job, true, nil
}

func (f *fakePlatform) Design(_ context.Context, id string) (io.ReadCloser, error) {
	f.mu.Lock()
	f.designCalls++
	hold, err, text := f.holdDesign, f.designErr, f.designs[id]
	f.mu.Unlock()
	if hold != nil {
		<-hold
	}
	if err != nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewReader([]byte(text))), nil
}

func (f *fakePlatform) SendReads(_ context.Context, id string, reads io.Reader, size int64, info *platform.ReadInfo) error {
	data, err := io.ReadAll(reads)
	if err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.readsErr != nil {
		return f.readsErr
	}
	if int64(len(data)) != size {
		return errors.New("the announced size differs from what was sent")
	}
	if f.reads == nil {
		f.reads = map[string]string{}
	}
	f.reads[id] = string(data)
	f.readInfo = info
	f.events = append(f.events, "reads")
	return nil
}

func (f *fakePlatform) Complete(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.onComplete != nil {
		f.onComplete()
	}
	if f.completeErr != nil {
		return f.completeErr
	}
	f.completed = append(f.completed, id)
	f.events = append(f.events, "complete")
	return nil
}

func (f *fakePlatform) Fail(_ context.Context, id, reason string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failed[id] = reason
	return nil
}

func (f *fakePlatform) calls() (designs, completes, fails int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.designCalls, len(f.completed), len(f.failed)
}

// newStation builds a station around a fake platform holding one write job,
// and a real vault in a temp folder. The job has been polled: it is waiting
// for the operator.
func newStation(t *testing.T) (*Station, *fakePlatform, *vault.Vault) {
	t.Helper()
	p := &fakePlatform{
		queue: []platform.Job{{
			ID: jobID, Kind: "write", PackageID: packageID, StrandCount: 2,
			ClaimedAt: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC),
		}},
		designs: map[string]string{jobID: design},
		failed:  map[string]string{},
	}
	v, err := vault.Open(filepath.Join(t.TempDir(), "vault"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := New(p, v, &fakeCodec{}, filepath.Join(t.TempDir(), "pending"))
	if err != nil {
		t.Fatal(err)
	}
	if n, err := st.Poll(context.Background()); err != nil || n != 1 {
		t.Fatalf("Poll = %d, %v; want 1 job claimed", n, err)
	}
	return st, p, v
}

func vaultFiles(t *testing.T, v *vault.Vault) []vault.Item {
	t.Helper()
	items, err := v.List()
	if err != nil {
		t.Fatal(err)
	}
	return items
}

func TestNoApprovalMeansNoWrite(t *testing.T) {
	st, p, v := newStation(t)

	// The job was claimed and nobody decided anything. Poll a few more times,
	// as the timer would.
	for range 3 {
		if _, err := st.Poll(context.Background()); err != nil {
			t.Fatal(err)
		}
	}

	waiting := st.Waiting()
	if len(waiting) != 1 || waiting[0].Job.ID != jobID {
		t.Fatalf("waiting = %+v, want the one job", waiting)
	}
	if items := vaultFiles(t, v); len(items) != 0 {
		t.Errorf("the vault holds %d files, want 0: nothing was approved", len(items))
	}
	// Not only was nothing stored: the design was never even asked for.
	if designs, completes, fails := p.calls(); designs != 0 || completes != 0 || fails != 0 {
		t.Errorf("without a decision the lab fetched %d designs and reported %d done, %d failed; want 0, 0, 0", designs, completes, fails)
	}
}

func TestTheVaultFileEqualsTheDesign(t *testing.T) {
	st, p, v := newStation(t)
	// At the moment the platform is told "done", the file must already be in
	// the vault, complete.
	var atComplete []byte
	p.onComplete = func() { atComplete, _ = os.ReadFile(v.Path(packageID)) }

	if err := st.Approve(context.Background(), jobID, ReadOptions{}); err != nil {
		t.Fatalf("Approve failed: %v", err)
	}

	stored, err := os.ReadFile(v.Path(packageID))
	if err != nil {
		t.Fatalf("no vault file: %v", err)
	}
	if string(stored) != design {
		t.Errorf("the vault file differs from the design:\n got %q\nwant %q", stored, design)
	}
	if filepath.Base(v.Path(packageID)) != packageID+".fasta" {
		t.Errorf("vault path = %s, want <package id>.fasta", v.Path(packageID))
	}
	if string(atComplete) != design {
		t.Errorf("the platform was told done before the file was in the vault")
	}
	if _, completes, fails := p.calls(); completes != 1 || fails != 0 {
		t.Errorf("%d completes and %d fails, want 1 and 0", completes, fails)
	}
	if len(st.Waiting()) != 0 {
		t.Errorf("the job is still waiting after approval")
	}
}

func TestRejectFailsTheJob(t *testing.T) {
	st, p, v := newStation(t)

	if err := st.Reject(context.Background(), jobID, "The order looks wrong."); err != nil {
		t.Fatalf("Reject failed: %v", err)
	}

	if got := p.failed[jobID]; got != "The order looks wrong." {
		t.Errorf("the platform was told %q, want the operator's reason", got)
	}
	if designs, completes, _ := p.calls(); designs != 0 || completes != 0 {
		t.Errorf("a rejected job fetched %d designs and reported %d done, want 0 and 0", designs, completes)
	}
	if items := vaultFiles(t, v); len(items) != 0 {
		t.Errorf("a rejected job left %d files in the vault", len(items))
	}
	if len(st.Waiting()) != 0 {
		t.Errorf("the job is still waiting after rejection")
	}
}

func TestRejectNeedsAReason(t *testing.T) {
	st, p, _ := newStation(t)

	if err := st.Reject(context.Background(), jobID, "   "); err == nil {
		t.Fatal("a rejection without a reason was accepted")
	}
	if _, _, fails := p.calls(); fails != 0 || len(st.Waiting()) != 1 {
		t.Errorf("the job was failed without a reason")
	}
}

func TestADecisionOnAnUnknownJobIsRefused(t *testing.T) {
	st, _, _ := newStation(t)
	const unknown = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"

	if err := st.Approve(context.Background(), unknown, ReadOptions{}); !errors.Is(err, ErrNotWaiting) {
		t.Errorf("Approve: err = %v, want ErrNotWaiting", err)
	}
	if err := st.Reject(context.Background(), unknown, "no"); !errors.Is(err, ErrNotWaiting) {
		t.Errorf("Reject: err = %v, want ErrNotWaiting", err)
	}
}

func TestADesignThatCannotBeFetchedWritesNothing(t *testing.T) {
	st, p, v := newStation(t)
	p.designErr = errors.New("the platform is down")

	if err := st.Approve(context.Background(), jobID, ReadOptions{}); err == nil {
		t.Fatal("Approve succeeded without a design")
	}

	if items := vaultFiles(t, v); len(items) != 0 {
		t.Errorf("%d files in the vault, want 0", len(items))
	}
	if _, completes, _ := p.calls(); completes != 0 {
		t.Errorf("the job was reported done")
	}
	// The job stays, with the reason shown, so the operator can try again.
	waiting := st.Waiting()
	if len(waiting) != 1 || waiting[0].LastError == "" || waiting[0].Busy {
		t.Errorf("waiting = %+v, want the job back with its error", waiting)
	}
}

func TestAReportThatFailsCanBeRetried(t *testing.T) {
	st, p, v := newStation(t)
	p.completeErr = errors.New("the platform is down")
	if err := st.Approve(context.Background(), jobID, ReadOptions{}); err == nil {
		t.Fatal("Approve succeeded although the platform was not told")
	}
	if len(st.Waiting()) != 1 {
		t.Fatalf("the job was dropped although the platform does not know it is done")
	}

	// The platform is back; the operator presses Approve again.
	p.mu.Lock()
	p.completeErr = nil
	p.mu.Unlock()
	if err := st.Approve(context.Background(), jobID, ReadOptions{}); err != nil {
		t.Fatalf("second Approve failed: %v", err)
	}

	if stored, _ := os.ReadFile(v.Path(packageID)); string(stored) != design {
		t.Errorf("the vault file differs from the design after the retry")
	}
	if len(st.Waiting()) != 0 {
		t.Errorf("the job is still waiting")
	}
}

func TestTwoClicksOnApproveWriteOnce(t *testing.T) {
	st, p, _ := newStation(t)
	p.holdDesign = make(chan struct{}) // the first approval will stop half-way

	first := make(chan error, 1)
	go func() { first <- st.Approve(context.Background(), jobID, ReadOptions{}) }()

	// Wait until the first approval is inside the platform call.
	deadline := time.After(2 * time.Second)
	for {
		if designs, _, _ := p.calls(); designs == 1 {
			break
		}
		select {
		case <-deadline:
			t.Fatal("the first approval never started")
		case <-time.After(time.Millisecond):
		}
	}

	// The second click, and a reject for good measure, while the first is busy.
	if err := st.Approve(context.Background(), jobID, ReadOptions{}); !errors.Is(err, ErrBusy) {
		t.Errorf("second Approve: err = %v, want ErrBusy", err)
	}
	if err := st.Reject(context.Background(), jobID, "too late"); !errors.Is(err, ErrBusy) {
		t.Errorf("Reject during an approval: err = %v, want ErrBusy", err)
	}
	if waiting := st.Waiting(); len(waiting) != 1 || !waiting[0].Busy {
		t.Errorf("waiting = %+v, want the job shown as busy", waiting)
	}

	close(p.holdDesign)
	if err := <-first; err != nil {
		t.Fatalf("the first approval failed: %v", err)
	}
	if designs, completes, fails := p.calls(); designs != 1 || completes != 1 || fails != 0 {
		t.Errorf("%d designs, %d completes, %d fails; want 1, 1, 0", designs, completes, fails)
	}
}

func TestWaitingJobsSurviveARestart(t *testing.T) {
	p := &fakePlatform{
		queue:   []platform.Job{{ID: jobID, Kind: "write", PackageID: packageID}},
		designs: map[string]string{jobID: design},
		failed:  map[string]string{},
	}
	dir := t.TempDir()
	v, err := vault.Open(filepath.Join(dir, "vault"))
	if err != nil {
		t.Fatal(err)
	}
	before, err := New(p, v, &fakeCodec{}, filepath.Join(dir, "pending"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := before.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}

	// The lab stops and starts again. The platform will not hand the job out
	// twice, so the lab must remember it by itself.
	after, err := New(p, v, &fakeCodec{}, filepath.Join(dir, "pending"))
	if err != nil {
		t.Fatal(err)
	}

	if waiting := after.Waiting(); len(waiting) != 1 || waiting[0].Job.ID != jobID || waiting[0].Busy {
		t.Fatalf("after the restart: waiting = %+v, want the job", waiting)
	}
	if err := after.Approve(context.Background(), jobID, ReadOptions{}); err != nil {
		t.Fatalf("Approve after the restart failed: %v", err)
	}
	// Decided jobs are forgotten for good.
	again, err := New(p, v, &fakeCodec{}, filepath.Join(dir, "pending"))
	if err != nil {
		t.Fatal(err)
	}
	if n := len(again.Waiting()); n != 0 {
		t.Errorf("%d jobs waiting after a second restart, want 0", n)
	}
}

func TestRunPollsUntilCancelled(t *testing.T) {
	p := &fakePlatform{designs: map[string]string{}, failed: map[string]string{}}
	v, err := vault.Open(filepath.Join(t.TempDir(), "vault"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := New(p, v, &fakeCodec{}, filepath.Join(t.TempDir(), "pending"))
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { st.Run(ctx, 5*time.Millisecond); close(done) }()

	// A job appears on the platform while the lab is running.
	p.mu.Lock()
	p.queue = append(p.queue, platform.Job{ID: jobID, Kind: "write", PackageID: packageID})
	p.mu.Unlock()

	deadline := time.After(2 * time.Second)
	for len(st.Waiting()) == 0 {
		select {
		case <-deadline:
			t.Fatal("the poller never picked the job up")
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after being cancelled")
	}
}

func TestTheReadBackIsSentBeforeTheJobIsReportedDone(t *testing.T) {
	st, p, v := newStation(t)

	if err := st.Approve(context.Background(), jobID, ReadOptions{}); err != nil {
		t.Fatalf("Approve failed: %v", err)
	}

	// What is sent is what the VAULT holds, read back from disk: that is the
	// evidence the platform checks before deleting its own copies.
	stored, err := os.ReadFile(v.Path(packageID))
	if err != nil {
		t.Fatal(err)
	}
	if p.reads[jobID] != string(stored) || p.reads[jobID] != design {
		t.Errorf("the read sent to the platform is %q, want the vault file", p.reads[jobID])
	}
	if len(p.events) != 2 || p.events[0] != "reads" || p.events[1] != "complete" {
		t.Errorf("order = %v, want reads then complete", p.events)
	}
}

func TestWithoutTheReadBackTheJobIsNotReportedDone(t *testing.T) {
	st, p, v := newStation(t)
	p.readsErr = errors.New("the platform is down")

	if err := st.Approve(context.Background(), jobID, ReadOptions{}); err == nil {
		t.Fatal("Approve succeeded although the read-back was not delivered")
	}

	if _, completes, _ := p.calls(); completes != 0 {
		t.Errorf("the job was reported done without its read-back")
	}
	// The sequence stays in the vault and the job stays on the list: the
	// operator approves again once the platform is back.
	if _, err := os.Stat(v.Path(packageID)); err != nil {
		t.Errorf("the vault file is gone: %v", err)
	}
	if waiting := st.Waiting(); len(waiting) != 1 || waiting[0].LastError == "" {
		t.Errorf("waiting = %+v, want the job back with its error", waiting)
	}
}
