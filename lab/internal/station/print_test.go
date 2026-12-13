package station

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

// manyStrands builds a design of n strands.
func manyStrands(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, ">strand_%06d\nACGTACGTTTGACCAACGTACGTTTGACCAACGTACGTTTGACCA\n", i)
	}
	return b.String()
}

func TestThePrinterPassesTheDesignThroughUnchanged(t *testing.T) {
	text := manyStrands(100)
	last := 0
	p := newPrinter(strings.NewReader(text), 100, 0, nil, func(printed int) { last = printed })

	got, err := io.ReadAll(p)

	if err != nil {
		t.Fatalf("reading through the printer failed: %v", err)
	}
	// The simulation is a pace and a counter. It must never change a letter:
	// what lands in the vault is checked against the file's checksum later.
	if string(got) != text {
		t.Errorf("the printer changed the design: %d bytes out, %d in", len(got), len(text))
	}
	if last != 100 {
		t.Errorf("the printer counted %d strands, want 100", last)
	}
}

func TestThePrinterSpreadsTheStrandsOverTheDuration(t *testing.T) {
	// A clock the test owns: pausing moves it forward, nothing really waits.
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	start := now
	var pauses []time.Duration
	var progress []int
	p := newPrinter(strings.NewReader(manyStrands(100)), 100, 10*time.Second,
		func(d time.Duration) error { pauses = append(pauses, d); now = now.Add(d); return nil },
		func(printed int) { progress = append(progress, printed) })
	p.now = func() time.Time { return now }

	if _, err := io.ReadAll(p); err != nil {
		t.Fatal(err)
	}

	if got := now.Sub(start); got != 10*time.Second {
		t.Errorf("printing took %v on the test's clock, want 10s", got)
	}
	if len(pauses) < 5 {
		t.Errorf("%d pauses: the strands were not spread out", len(pauses))
	}
	for i := 1; i < len(progress); i++ {
		if progress[i] < progress[i-1] {
			t.Fatalf("progress went backwards: %v", progress)
		}
	}
	if len(progress) == 0 || progress[len(progress)-1] != 100 {
		t.Errorf("progress ended at %v, want 100", progress)
	}
}

func TestWhilePrintingTheVaultIsEmptyAndTheProgressShows(t *testing.T) {
	st, p, v := newStation(t)
	st.PrintDuration = 5 * time.Second
	// Called at each pause of the print: look at the world half-way.
	var filesDuring, printedDuring []int
	st.pause = func(context.Context, time.Duration) error {
		filesDuring = append(filesDuring, len(vaultFiles(t, v)))
		w := st.Waiting()
		if len(w) != 1 || !w[0].Busy {
			t.Errorf("during the print the job should be waiting and busy: %+v", w)
		}
		printedDuring = append(printedDuring, w[0].Printed)
		return nil
	}

	if err := st.Approve(context.Background(), jobID, ReadOptions{}); err != nil {
		t.Fatalf("Approve failed: %v", err)
	}

	if len(filesDuring) == 0 {
		t.Fatal("the print never paused")
	}
	// All or nothing, as before: the sequence takes its place in the vault
	// only once the last strand is printed.
	for _, n := range filesDuring {
		if n != 0 {
			t.Errorf("the vault held %d sequences during the print, want 0", n)
		}
	}
	if printedDuring[len(printedDuring)-1] != 2 {
		t.Errorf("progress during the print = %v, want it to reach 2 strands", printedDuring)
	}
	stored, _, err := v.Read(packageID)
	if err != nil {
		t.Fatal(err)
	}
	defer stored.Close()
	if got, _ := io.ReadAll(stored); string(got) != design {
		t.Errorf("the vault holds %q, want the design", got)
	}
	if _, completes, _ := p.calls(); completes != 1 {
		t.Errorf("the platform was told done %d times, want 1", completes)
	}
}

func TestAPrintThatIsCutShortWritesNothing(t *testing.T) {
	st, p, v := newStation(t)
	st.PrintDuration = 5 * time.Second
	st.pause = func(context.Context, time.Duration) error { return context.DeadlineExceeded }

	err := st.Approve(context.Background(), jobID, ReadOptions{})

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Approve = %v, want the interruption", err)
	}
	if n := len(vaultFiles(t, v)); n != 0 {
		t.Errorf("an interrupted print left %d sequences in the vault", n)
	}
	if _, completes, _ := p.calls(); completes != 0 || len(p.reads) != 0 {
		t.Errorf("the platform was told about a print that did not finish")
	}
	if w := st.Waiting(); len(w) != 1 || w[0].Busy || w[0].LastError == "" || w[0].Printed != 0 {
		t.Errorf("the job should wait again, with the problem and no progress: %+v", w)
	}
}

func TestPreviewOfAWriteJobShowsTheDesignAndWritesNothing(t *testing.T) {
	st, p, v := newStation(t)

	preview, err := st.PreviewJob(context.Background(), jobID)

	if err != nil {
		t.Fatalf("PreviewJob failed: %v", err)
	}
	if preview.FromVault || preview.PackageID != packageID || preview.Total != 2 {
		t.Errorf("preview = %+v; want the platform's design of package %s, 2 strands", preview, packageID)
	}
	want := []Strand{{Title: "strand_000001", Letters: "ACGTACGT"}, {Title: "strand_000002", Letters: "TTGACCA"}}
	if len(preview.Strands) != 2 || preview.Strands[0] != want[0] || preview.Strands[1] != want[1] {
		t.Errorf("strands = %+v, want %+v", preview.Strands, want)
	}
	// Looking is not deciding: nothing is stored, nothing is reported, and
	// the job still waits for Print or Reject.
	if n := len(vaultFiles(t, v)); n != 0 {
		t.Errorf("a preview left %d sequences in the vault", n)
	}
	designs, completes, fails := p.calls()
	if designs != 1 || completes != 0 || fails != 0 || len(p.reads) != 0 {
		t.Errorf("designs %d, completes %d, fails %d, reads %d; want 1, 0, 0, 0", designs, completes, fails, len(p.reads))
	}
	if w := st.Waiting(); len(w) != 1 || w[0].Busy {
		t.Errorf("after a preview the job should still wait, not busy: %+v", w)
	}
}

func TestPollingNeverFetchesADesignForAPreview(t *testing.T) {
	st, p, _ := newStation(t)

	for range 3 {
		if _, err := st.Poll(context.Background()); err != nil {
			t.Fatal(err)
		}
	}

	// The design is fetched when the operator clicks Preview or Print, and
	// at no other time.
	if designs, _, _ := p.calls(); designs != 0 {
		t.Errorf("%d designs fetched without any click", designs)
	}
}

func TestPreviewShowsOnlyTheFirstStrands(t *testing.T) {
	st, p, _ := newStation(t)
	p.designs[jobID] = manyStrands(12)
	if err := st.Approve(context.Background(), jobID, ReadOptions{}); err != nil {
		t.Fatal(err)
	}

	preview, err := st.PreviewStored(packageID)

	if err != nil {
		t.Fatalf("PreviewStored failed: %v", err)
	}
	// From the vault, the total is counted in the file itself.
	if !preview.FromVault || len(preview.Strands) != PreviewStrands || preview.Total != 12 {
		t.Errorf("from vault %v, %d strands shown of %d; want true, %d of 12", preview.FromVault, len(preview.Strands), preview.Total, PreviewStrands)
	}
	if last := preview.Strands[PreviewStrands-1].Title; last != "strand_000003" {
		t.Errorf("last strand shown = %q, want strand_000003", last)
	}
	if designs, _, _ := p.calls(); designs != 1 {
		t.Errorf("a preview of a stored sequence asked the platform: %d design calls, want 1 (the print)", designs)
	}
}

func TestPreviewOfAJobAboutAStoredSequenceReadsTheVault(t *testing.T) {
	// A discard job (the same holds for a read job): the sequence is in the
	// vault already, so the preview never leaves the lab.
	st, p, _ := newDiscardStation(t)

	preview, err := st.PreviewJob(context.Background(), jobID)

	if err != nil {
		t.Fatalf("PreviewJob failed: %v", err)
	}
	if !preview.FromVault || preview.Total != 2 || len(preview.Strands) != 2 {
		t.Errorf("preview = %+v, want the 2 strands from the vault", preview)
	}
	if designs, _, _ := p.calls(); designs != 0 {
		t.Errorf("the platform was asked for a design: %d calls", designs)
	}
}

func TestAPreviewOfWhatIsNotThereIsRefused(t *testing.T) {
	st, _, _ := newStation(t)

	if _, err := st.PreviewJob(context.Background(), "dddddddd-dddd-4ddd-8ddd-dddddddddddd"); !errors.Is(err, ErrNotWaiting) {
		t.Errorf("preview of an unknown job = %v, want ErrNotWaiting", err)
	}
	if _, err := st.PreviewStored(packageID); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("preview of a sequence not in the vault = %v, want os.ErrNotExist", err)
	}
	if _, err := st.PreviewStored("../pending/" + jobID); err == nil {
		t.Errorf("a preview outside the vault was accepted")
	}
}
