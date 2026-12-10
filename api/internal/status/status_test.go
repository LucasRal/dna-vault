package status

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// move is one step from a status to another. A struct groups named fields,
// like a small object type.
type move struct {
	from, to Status
}

// allowedMoves is the whole lifecycle, written out by hand. Every pair that is
// not in this list must be refused.
var allowedMoves = []move{
	{Uploaded, Encoded},           // the codec worker produced the design
	{Encoded, AwaitingWrite},      // the write job is queued for the lab
	{AwaitingWrite, Written},      // the operator approved; the lab stored it
	{Written, Vaulted},            // read-back verified; platform copies purged
	{Vaulted, RecoveryRequested},  // the customer asks for the file
	{RecoveryRequested, Restored}, // decoded and checksum matched
	{RecoveryRequested, Vaulted},  // the recovery failed; the DNA is still safe
	{Restored, Vaulted},           // downloaded, or the copy's time is over
	{Restored, RecoveryRequested}, // the DNA is still there: ask again
	{Uploaded, Failed},            // a step before vaulting failed...
	{Encoded, Failed},             //
	{AwaitingWrite, Failed},       //
	{Written, Failed},             // ...and only those steps can fail a package
}

func TestCanMoveForEveryPair(t *testing.T) {
	// Two nested loops over all statuses: 8 x 8 = 64 pairs, each one checked.
	// `range` walks a list; `_` ignores the index we do not need.
	for _, from := range All() {
		for _, to := range All() {
			want := slices.Contains(allowedMoves, move{from, to})

			// t.Run makes a named sub-test, so a failure says which pair.
			t.Run(string(from)+" to "+string(to), func(t *testing.T) {
				if got := CanMove(from, to); got != want {
					t.Errorf("CanMove(%q, %q) = %v, want %v", from, to, got, want)
				}
			})
		}
	}
}

func TestThereAreEightStatusesWithNoRepeat(t *testing.T) {
	all := All()
	if len(all) != 8 {
		t.Fatalf("All() has %d statuses, want 8", len(all))
	}
	seen := map[Status]bool{}
	for _, s := range all {
		if seen[s] {
			t.Errorf("status %q is listed twice", s)
		}
		seen[s] = true
	}
}

func TestNoStatusMovesToItself(t *testing.T) {
	for _, s := range All() {
		if CanMove(s, s) {
			t.Errorf("CanMove(%q, %q) = true, want false", s, s)
		}
	}
}

func TestAFailedRecoveryReturnsToVaultedNotFailed(t *testing.T) {
	// The outcome of a recovery is stored on the recovery request. The package
	// itself goes back to vaulted: the DNA is intact and can be read again.
	if !CanMove(RecoveryRequested, Vaulted) {
		t.Error("a failed recovery must return the package to vaulted")
	}
	if CanMove(RecoveryRequested, Failed) {
		t.Error("a failed recovery must not fail the package")
	}
}

func TestOnceVaultedAPackageCanNeverFail(t *testing.T) {
	// `failed` is only for the steps before vaulting.
	for _, from := range []Status{Vaulted, RecoveryRequested, Restored} {
		if CanMove(from, Failed) {
			t.Errorf("%q must not move to failed", from)
		}
	}
	// Failed is the end: nothing leaves it.
	for _, to := range All() {
		if CanMove(Failed, to) {
			t.Errorf("failed must not move to %q", to)
		}
	}
}

func TestUnknownStatusesAreRefused(t *testing.T) {
	if Valid("lost") {
		t.Error(`Valid("lost") = true, want false`)
	}
	if !Valid("vaulted") {
		t.Error(`Valid("vaulted") = false, want true`)
	}
	if CanMove("lost", Encoded) || CanMove(Uploaded, "lost") {
		t.Error("a move from or to an unknown status must be refused")
	}
}

// The same list of statuses is written in three places: this package, the
// database constraint and the API contract. These two tests fail if one of
// them drifts from the others.

func TestMigrationAllowsExactlyTheSameStatuses(t *testing.T) {
	sql := readFile(t, "../../migrations/00001_init.sql")

	// Find: CONSTRAINT packages_status_check CHECK (status IN ('a', 'b', ...))
	re := regexp.MustCompile(`packages_status_check\s+CHECK\s*\(\s*status\s+IN\s*\(([^)]*)\)`)
	found := re.FindStringSubmatch(sql)
	if found == nil {
		t.Fatal("constraint packages_status_check not found in the migration")
	}

	var got []string
	for _, part := range strings.Split(found[1], ",") {
		got = append(got, strings.Trim(strings.TrimSpace(part), "'"))
	}
	assertSameStatuses(t, "migration", got)
}

func TestOpenAPIListsExactlyTheSameStatuses(t *testing.T) {
	yaml := readFile(t, "../../openapi.yaml")

	// Read the "- value" lines that follow "PackageStatus:" and its "enum:".
	var got []string
	inSchema, inEnum := false, false
	for _, line := range strings.Split(yaml, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == "PackageStatus:":
			inSchema = true
		case inSchema && trimmed == "enum:":
			inEnum = true
		case inEnum && strings.HasPrefix(trimmed, "- "):
			got = append(got, strings.TrimPrefix(trimmed, "- "))
		case inEnum:
			inSchema, inEnum = false, false
		}
	}
	assertSameStatuses(t, "openapi.yaml", got)
}

// readFile returns the text of a file, or stops the test if it cannot be read.
// t.Helper() makes failures point at the caller, not at this function.
func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("cannot read %s: %v", path, err)
	}
	return string(data)
}

func assertSameStatuses(t *testing.T, where string, got []string) {
	t.Helper()
	var want []string
	for _, s := range All() {
		want = append(want, string(s))
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("%s has statuses %v, want %v", where, got, want)
	}
}
