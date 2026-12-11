package store

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func TestPackageEventsTellTheStoryInOrder(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	// Bring one package to awaiting_write, and upload another: its events
	// must not appear in the first one's list.
	id := awaitingWrite(t, st)
	uploadPackages(t, st, 1)

	events, err := st.PackageEvents(ctx, "demo", id)
	if err != nil {
		t.Fatalf("PackageEvents failed: %v", err)
	}
	var actions []string
	for i, e := range events {
		actions = append(actions, e.Action)
		if i > 0 && e.ID <= events[i-1].ID {
			t.Errorf("events are not in order: %d after %d", e.ID, events[i-1].ID)
		}
		if e.Actor == "" || e.CreatedAt.IsZero() || !json.Valid(e.Detail) {
			t.Errorf("incomplete event: %+v", e)
		}
	}
	want := []string{"package.uploaded", "package.encoded", "package.awaiting_write"}
	if len(actions) != len(want) {
		t.Fatalf("actions = %v, want %v", actions, want)
	}
	for i := range want {
		if actions[i] != want[i] {
			t.Fatalf("actions = %v, want %v", actions, want)
		}
	}
}

func TestPackageEventsAreOnlyForTheOwner(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	p := uploadPackages(t, st, 1)[0]

	if _, err := st.PackageEvents(ctx, "someone-else", p.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("another owner got: %v, want ErrNotFound", err)
	}
	if _, err := st.PackageEvents(ctx, "demo", "55555555-5555-4555-8555-555555555555"); !errors.Is(err, ErrNotFound) {
		t.Errorf("an unknown package gave: %v, want ErrNotFound", err)
	}
}
