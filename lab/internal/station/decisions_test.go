package station

import (
	"context"
	"testing"
)

func TestADecisionIsRememberedWithWhatWasDecided(t *testing.T) {
	st, _, _ := newStation(t)
	if len(st.Decisions()) != 0 {
		t.Fatalf("a new station already has decisions")
	}

	if err := st.Approve(context.Background(), jobID, ReadOptions{}); err != nil {
		t.Fatal(err)
	}

	got := st.Decisions()
	if len(got) != 1 {
		t.Fatalf("%d decisions remembered, want 1", len(got))
	}
	d := got[0]
	if d.Kind != "write" || d.Outcome != "done" || d.PackageID != packageID || d.StrandCount != 2 || d.At.IsZero() {
		t.Errorf("decision = %+v, want the write of package %s, done, 2 strands, with its time", d, packageID)
	}
}

func TestARejectionIsRememberedWithItsReason(t *testing.T) {
	st, _, _ := newStation(t)

	if err := st.Reject(context.Background(), jobID, "The order looks wrong."); err != nil {
		t.Fatal(err)
	}

	got := st.Decisions()
	if len(got) != 1 || got[0].Outcome != "rejected" || got[0].Reason != "The order looks wrong." {
		t.Errorf("decisions = %+v, want one rejection with the operator's reason", got)
	}
}

func TestADecisionThatFailedIsNotRemembered(t *testing.T) {
	st, p, _ := newStation(t)
	p.completeErr = context.DeadlineExceeded

	if err := st.Approve(context.Background(), jobID, ReadOptions{}); err == nil {
		t.Fatal("Approve succeeded although the platform could not be told")
	}

	// The job is still waiting, with its error. It was not decided.
	if got := st.Decisions(); len(got) != 0 {
		t.Errorf("a failed attempt was remembered as a decision: %+v", got)
	}
}

func TestAReadIsRememberedWithItsErrorRate(t *testing.T) {
	st, _, _, _ := newReadStation(t)

	if err := st.Approve(context.Background(), readJobID, ReadOptions{ErrorRate: 0.04, Seed: 42}); err != nil {
		t.Fatal(err)
	}

	got := st.Decisions()
	if len(got) != 1 || got[0].Kind != "read" || got[0].ErrorRate != 0.04 {
		t.Errorf("decisions = %+v, want one read at 4%%", got)
	}
}

func TestOnlyTheLastFewDecisionsAreKeptNewestFirst(t *testing.T) {
	st, _, _ := newStation(t)
	for i := range MaxDecisions + 3 {
		st.record(Decision{Kind: "write", Outcome: "done", StrandCount: i})
	}

	got := st.Decisions()
	if len(got) != MaxDecisions {
		t.Fatalf("%d decisions kept, want %d", len(got), MaxDecisions)
	}
	if got[0].StrandCount != MaxDecisions+2 {
		t.Errorf("the first decision listed is number %d, want the newest (%d)", got[0].StrandCount, MaxDecisions+2)
	}
}
