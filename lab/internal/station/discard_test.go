package station

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dna-vault/lab/internal/platform"
	"dna-vault/lab/internal/vault"
)

const otherPackageID = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"

// newDiscardStation builds a station whose vault holds two sequences, and
// whose one waiting job asks to discard the first.
func newDiscardStation(t *testing.T) (*Station, *fakePlatform, *vault.Vault) {
	t.Helper()
	reason := "The sequence read back from the vault does not match the file."
	p := &fakePlatform{
		queue: []platform.Job{{
			ID: jobID, Kind: "discard", PackageID: packageID, Reason: &reason,
			ClaimedAt: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC),
		}},
		failed: map[string]string{},
	}
	v, err := vault.Open(filepath.Join(t.TempDir(), "vault"))
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{packageID, otherPackageID} {
		if _, err := v.Save(id, strings.NewReader(design)); err != nil {
			t.Fatal(err)
		}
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

func stored(t *testing.T, v *vault.Vault) []string {
	t.Helper()
	var ids []string
	for _, item := range vaultFiles(t, v) {
		ids = append(ids, item.PackageID)
	}
	return ids
}

func TestNoApprovalMeansNoDiscard(t *testing.T) {
	st, p, v := newDiscardStation(t)

	// Rule 4, for deleting: the job was claimed, and nobody decided. Polling
	// again and again deletes nothing.
	for range 3 {
		if _, err := st.Poll(context.Background()); err != nil {
			t.Fatal(err)
		}
	}

	if got := stored(t, v); len(got) != 2 {
		t.Errorf("the vault holds %v without any approval, want both sequences", got)
	}
	if _, completes, fails := p.calls(); completes != 0 || fails != 0 {
		t.Errorf("the platform was told something without a decision")
	}
	if w := st.Waiting(); len(w) != 1 || w[0].Job.Reason == nil {
		t.Errorf("the job is not waiting with its reason: %+v", w)
	}
}

func TestApprovingADiscardDeletesThatSequenceThenReportsDone(t *testing.T) {
	st, p, v := newDiscardStation(t)
	// At the moment the platform is told "done", the file is already gone.
	goneWhenReported := false
	p.onComplete = func() { goneWhenReported = len(stored(t, v)) == 1 }

	if err := st.Approve(context.Background(), jobID, ReadOptions{}); err != nil {
		t.Fatalf("Approve failed: %v", err)
	}

	if got := stored(t, v); len(got) != 1 || got[0] != otherPackageID {
		t.Errorf("the vault holds %v, want only the other package's sequence", got)
	}
	if !goneWhenReported {
		t.Errorf("the platform was told done before the sequence was deleted")
	}
	designs, completes, fails := p.calls()
	if designs != 0 || completes != 1 || fails != 0 || len(p.reads) != 0 {
		t.Errorf("designs %d, completes %d, fails %d, reads %d; want 0, 1, 0, 0", designs, completes, fails, len(p.reads))
	}
	if len(st.Waiting()) != 0 {
		t.Errorf("the job is still waiting after the discard")
	}
}

func TestADiscardOfASequenceAlreadyGoneStillCompletes(t *testing.T) {
	st, p, v := newDiscardStation(t)
	if err := v.Delete(packageID); err != nil {
		t.Fatal(err)
	}

	if err := st.Approve(context.Background(), jobID, ReadOptions{}); err != nil {
		t.Fatalf("Approve failed for a sequence that was already gone: %v", err)
	}
	if _, completes, _ := p.calls(); completes != 1 {
		t.Errorf("the platform was not told the discard is done")
	}
}

func TestRejectingADiscardKeepsTheSequence(t *testing.T) {
	st, p, v := newDiscardStation(t)

	if err := st.Reject(context.Background(), jobID, "Keep it: we want to look at this one."); err != nil {
		t.Fatalf("Reject failed: %v", err)
	}

	if got := stored(t, v); len(got) != 2 {
		t.Errorf("a rejected discard deleted something: the vault holds %v", got)
	}
	if got := p.failed[jobID]; got != "Keep it: we want to look at this one." {
		t.Errorf("the platform was told %q, want the operator's reason", got)
	}
	if len(st.Waiting()) != 0 {
		t.Errorf("the job is still waiting after rejection")
	}
}

func TestADiscardThatCannotBeReportedCanBeApprovedAgain(t *testing.T) {
	st, p, v := newDiscardStation(t)
	p.completeErr = errors.New("the platform is not answering")

	if err := st.Approve(context.Background(), jobID, ReadOptions{}); err == nil {
		t.Fatal("Approve succeeded although the platform could not be told")
	}
	// The file is gone, the job stays on the list with the problem.
	if w := st.Waiting(); len(w) != 1 || w[0].LastError == "" || w[0].Busy {
		t.Fatalf("the job should wait with an error: %+v", w)
	}

	// The second click finds nothing to delete, which is fine, and reports.
	p.completeErr = nil
	if err := st.Approve(context.Background(), jobID, ReadOptions{}); err != nil {
		t.Fatalf("the second Approve failed: %v", err)
	}
	if got := stored(t, v); len(got) != 1 || got[0] != otherPackageID {
		t.Errorf("the vault holds %v, want only the other package's sequence", got)
	}
}
