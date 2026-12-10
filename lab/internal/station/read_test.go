package station

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dna-vault/lab/internal/codec"
	"dna-vault/lab/internal/platform"
	"dna-vault/lab/internal/vault"
)

const readJobID = "99999999-9999-4999-8999-999999999999"

// fakeCodec stands in for the codec program. Like the real one, it reads the
// input file and writes a damaged copy to the output path. It records how it
// was called.
type fakeCodec struct {
	calls   int
	in, out string
	rate    float64
	seed    uint32
	err     error
}

func (f *fakeCodec) Corrupt(_ context.Context, in, out string, rate float64, seed uint32) error {
	f.calls++
	f.in, f.out, f.rate, f.seed = in, out, rate, seed
	if f.err != nil {
		return f.err
	}
	data, err := os.ReadFile(in)
	if err != nil {
		return err
	}
	// "Damage": every G becomes a T.
	return os.WriteFile(out, []byte(strings.ReplaceAll(string(data), "G", "T")), 0o600)
}

// newReadStation builds a station whose vault already holds the sequence of
// the package, with one READ job polled and waiting for the operator.
func newReadStation(t *testing.T) (*Station, *fakePlatform, *vault.Vault, *fakeCodec) {
	t.Helper()
	p := &fakePlatform{
		queue: []platform.Job{{
			ID: readJobID, Kind: "read", PackageID: packageID, StrandCount: 2,
			ClaimedAt: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC),
		}},
		designs: map[string]string{},
		failed:  map[string]string{},
	}
	v, err := vault.Open(filepath.Join(t.TempDir(), "vault"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.Save(packageID, strings.NewReader(design)); err != nil {
		t.Fatal(err)
	}
	cdc := &fakeCodec{}
	st, err := New(p, v, cdc, filepath.Join(t.TempDir(), "pending"))
	if err != nil {
		t.Fatal(err)
	}
	if n, err := st.Poll(context.Background()); err != nil || n != 1 {
		t.Fatalf("Poll = %d, %v; want 1 job claimed", n, err)
	}
	return st, p, v, cdc
}

func TestNoApprovalMeansNoRead(t *testing.T) {
	st, p, _, cdc := newReadStation(t)

	for range 3 {
		if _, err := st.Poll(context.Background()); err != nil {
			t.Fatal(err)
		}
	}

	// The job waits. The sequence was not read, and nothing left the lab.
	if waiting := st.Waiting(); len(waiting) != 1 || waiting[0].Job.Kind != "read" {
		t.Fatalf("waiting = %+v, want the one read job", waiting)
	}
	if cdc.calls != 0 {
		t.Errorf("the sequence was read %d times without approval", cdc.calls)
	}
	if len(p.reads) != 0 {
		t.Errorf("a read was sent to the platform without approval")
	}
	if _, completes, fails := p.calls(); completes != 0 || fails != 0 {
		t.Errorf("%d done and %d failed reports without a decision", completes, fails)
	}
}

func TestAnApprovedReadSendsTheNoisyCopyWithItsRateAndSeed(t *testing.T) {
	st, p, v, cdc := newReadStation(t)

	err := st.Approve(context.Background(), readJobID, ReadOptions{ErrorRate: 0.04, Seed: 42})
	if err != nil {
		t.Fatalf("Approve failed: %v", err)
	}

	// The codec read the vault file and wrote somewhere else.
	if cdc.in != v.Path(packageID) || cdc.rate != 0.04 || cdc.seed != 42 {
		t.Errorf("codec called with in=%s rate=%v seed=%d", cdc.in, cdc.rate, cdc.seed)
	}
	if strings.HasPrefix(cdc.out, v.Dir()) {
		t.Errorf("the noisy copy was written inside the vault: %s", cdc.out)
	}
	// What was sent is the noisy copy, labelled with how it was made.
	want := strings.ReplaceAll(design, "G", "T")
	if p.reads[readJobID] != want {
		t.Errorf("sent %q, want the noisy copy %q", p.reads[readJobID], want)
	}
	if p.readInfo == nil || p.readInfo.ErrorRate != 0.04 || p.readInfo.Seed != 42 {
		t.Errorf("read info = %+v, want rate 0.04 and seed 42", p.readInfo)
	}
	if len(p.events) != 2 || p.events[0] != "reads" || p.events[1] != "complete" {
		t.Errorf("order = %v, want reads then complete", p.events)
	}
	// The noisy copy does not stay on the lab's disk, and the job is decided.
	if _, err := os.Stat(cdc.out); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the noisy copy %s was left behind", cdc.out)
	}
	if len(st.Waiting()) != 0 {
		t.Errorf("the job is still waiting")
	}
	// A read job never touches the design endpoint.
	if designs, _, _ := p.calls(); designs != 0 {
		t.Errorf("a read job fetched a design")
	}
}

func TestTheVaultFileIsUnchangedAfterAReadAtFourPercent(t *testing.T) {
	// This one uses the REAL codec program, because the claim is about what
	// that program does to the file it is pointed at.
	codecPath := realCodec(t)

	p := &fakePlatform{
		queue:   []platform.Job{{ID: readJobID, Kind: "read", PackageID: packageID}},
		designs: map[string]string{},
		failed:  map[string]string{},
	}
	v, err := vault.Open(filepath.Join(t.TempDir(), "vault"))
	if err != nil {
		t.Fatal(err)
	}
	// A sequence long enough for 4% to mean something: 200 strands of 120.
	var sequence strings.Builder
	for i := 1; i <= 200; i++ {
		fmt.Fprintf(&sequence, ">strand_%06d\n%s\n", i, strings.Repeat("ACGTTGCA", 15))
	}
	if _, err := v.Save(packageID, strings.NewReader(sequence.String())); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(v.Path(packageID))
	if err != nil {
		t.Fatal(err)
	}

	st, err := New(p, v, codec.Runner{Path: codecPath, Timeout: time.Minute}, filepath.Join(t.TempDir(), "pending"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := st.Approve(context.Background(), readJobID, ReadOptions{ErrorRate: 0.04, Seed: 7}); err != nil {
		t.Fatalf("Approve failed: %v", err)
	}

	// The vault: same bytes, same modification time, same size.
	stored, err := os.ReadFile(v.Path(packageID))
	if err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(v.Path(packageID))
	if string(stored) != sequence.String() {
		t.Fatalf("the vault file was changed by the read")
	}
	if !after.ModTime().Equal(before.ModTime()) || after.Size() != before.Size() {
		t.Errorf("the vault file was rewritten: time %v -> %v", before.ModTime(), after.ModTime())
	}

	// The read that left the lab: same shape, about 4% of the letters wrong.
	read := p.reads[readJobID]
	if len(read) != len(stored) {
		t.Fatalf("the read has %d bytes, the sequence %d", len(read), len(stored))
	}
	letters, wrong := 0, 0
	original := strings.Split(sequence.String(), "\n")
	for i, line := range strings.Split(read, "\n") {
		if strings.HasPrefix(line, ">") {
			if line != original[i] {
				t.Fatalf("a strand title was damaged: %q", line)
			}
			continue
		}
		for j := range line {
			letters++
			if line[j] != original[i][j] {
				wrong++
			}
		}
	}
	share := float64(wrong) / float64(letters)
	if share < 0.03 || share > 0.05 {
		t.Errorf("%d of %d letters differ (%.2f%%), want about 4%%", wrong, letters, share*100)
	}
	t.Logf("%d of %d letters differ in the read (%.2f%%); the vault file is untouched", wrong, letters, share*100)
}

// realCodec finds the codec program: CODEC_PATH, the PATH, or the build
// folder of the codec in this repository (`make test` builds it first).
func realCodec(t *testing.T) string {
	t.Helper()
	if path := os.Getenv("CODEC_PATH"); path != "" {
		return path
	}
	if path, err := exec.LookPath("codec"); err == nil {
		return path
	}
	for _, build := range []string{"debug", "release"} {
		path, _ := filepath.Abs(filepath.Join("..", "..", "..", "codec", "target", build, "codec"))
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}
	// In `make test` the codec is always built before these tests run, so a
	// skip there would hide a real gap: REQUIRE_CODEC turns it into a failure.
	if os.Getenv("REQUIRE_CODEC") != "" {
		t.Fatal("the codec program was not found, and REQUIRE_CODEC is set")
	}
	t.Skip("the codec program is not built: run `cargo build` in codec/ or `make test`")
	return ""
}

func TestAReadThatFailsLeavesTheJobWaiting(t *testing.T) {
	st, p, v, cdc := newReadStation(t)
	cdc.err = errors.New("the codec crashed")

	if err := st.Approve(context.Background(), readJobID, ReadOptions{ErrorRate: 0.01, Seed: 1}); err == nil {
		t.Fatal("Approve succeeded although the read failed")
	}

	if len(p.reads) != 0 {
		t.Errorf("a read was sent although the codec failed")
	}
	if waiting := st.Waiting(); len(waiting) != 1 || waiting[0].LastError == "" {
		t.Errorf("waiting = %+v, want the job back with its error", waiting)
	}
	if stored, _ := os.ReadFile(v.Path(packageID)); string(stored) != design {
		t.Errorf("the vault file changed")
	}
}

func TestAReadOfAPackageTheVaultDoesNotHoldIsRefused(t *testing.T) {
	st, p, v, cdc := newReadStation(t)
	// Make the file writable enough to remove, then remove it.
	if err := os.Remove(v.Path(packageID)); err != nil {
		t.Fatal(err)
	}

	err := st.Approve(context.Background(), readJobID, ReadOptions{ErrorRate: 0.01, Seed: 1})

	if err == nil || cdc.calls != 0 || len(p.reads) != 0 {
		t.Errorf("err = %v, codec calls = %d, reads sent = %d; want an error and nothing done", err, cdc.calls, len(p.reads))
	}
}

func TestRejectingAReadReportsTheReasonAndReadsNothing(t *testing.T) {
	st, p, _, cdc := newReadStation(t)

	if err := st.Reject(context.Background(), readJobID, "Not without a second signature."); err != nil {
		t.Fatalf("Reject failed: %v", err)
	}

	if p.failed[readJobID] != "Not without a second signature." {
		t.Errorf("the platform was told %q", p.failed[readJobID])
	}
	if cdc.calls != 0 || len(p.reads) != 0 {
		t.Errorf("a rejected read still read the sequence")
	}
}

func TestEachWaitingReadHasASuggestedSeed(t *testing.T) {
	st, _, _, _ := newReadStation(t)

	first := st.Waiting()[0].Seed
	// Shown before use, and stable: reloading the page does not change it.
	if again := st.Waiting()[0].Seed; again != first {
		t.Errorf("the suggested seed changed between two looks: %d then %d", first, again)
	}
}
