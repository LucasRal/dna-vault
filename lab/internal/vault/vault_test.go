package vault

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const id = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"

func open(t *testing.T) *Vault {
	t.Helper()
	v, err := Open(filepath.Join(t.TempDir(), "vault"))
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	return v
}

func TestSaveWritesExactlyWhatItIsGiven(t *testing.T) {
	v := open(t)
	const design = ">strand_000001\nACGT\n"

	n, err := v.Save(id, strings.NewReader(design))
	if err != nil || n != int64(len(design)) {
		t.Fatalf("Save = %d, %v; want %d bytes", n, err, len(design))
	}

	got, err := os.ReadFile(filepath.Join(v.Dir(), id+".fasta"))
	if err != nil || string(got) != design {
		t.Errorf("file = %q, %v; want the design", got, err)
	}
	items, err := v.List()
	if err != nil || len(items) != 1 || items[0].PackageID != id || items[0].Size != int64(len(design)) {
		t.Errorf("List = %+v, %v; want the one sequence", items, err)
	}
}

// brokenReader gives a few bytes, then fails: a download cut half-way.
type brokenReader struct{ sent bool }

func (r *brokenReader) Read(p []byte) (int, error) {
	if !r.sent {
		r.sent = true
		return copy(p, ">strand_000001\nAC"), nil
	}
	return 0, errors.New("connection lost")
}

func TestAnInterruptedSaveLeavesNoFile(t *testing.T) {
	v := open(t)

	if _, err := v.Save(id, &brokenReader{}); err == nil {
		t.Fatal("Save succeeded on a broken download")
	}

	// Neither a half-written sequence nor a leftover temp file.
	entries, err := os.ReadDir(v.Dir())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("%d entries left in the vault after a failed save, want 0", len(entries))
	}
}

func TestSaveRefusesAnythingThatIsNotAPackageID(t *testing.T) {
	v := open(t)
	// The id comes from the platform. The lab does not trust it with a file
	// name: a made-up id must never write outside the vault.
	for _, bad := range []string{"", "../escape", "../../etc/passwd", "a/b", id + "/..", "BBBBBBBB-BBBB-4BBB-8BBB-BBBBBBBBBBBB", id + ".fasta"} {
		if _, err := v.Save(bad, strings.NewReader("ACGT")); err == nil {
			t.Errorf("Save accepted the id %q", bad)
		}
	}
	entries, _ := os.ReadDir(filepath.Dir(v.Dir()))
	if len(entries) != 1 { // only the vault folder itself
		t.Errorf("something was written next to the vault: %d entries", len(entries))
	}
}

func TestReadGivesBackWhatWasSaved(t *testing.T) {
	v := open(t)
	const design = ">strand_000001\nACGT\n"
	if _, err := v.Save(id, strings.NewReader(design)); err != nil {
		t.Fatal(err)
	}

	file, size, err := v.Read(id)
	if err != nil {
		t.Fatalf("Read failed: %v", err)
	}
	defer file.Close()

	got, _ := io.ReadAll(file)
	if string(got) != design || size != int64(len(design)) {
		t.Errorf("Read = %q (%d bytes), want the saved design", got, size)
	}

	if _, _, err := v.Read("cccccccc-cccc-4ccc-8ccc-cccccccccccc"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("reading a sequence that is not stored: err = %v, want not-exist", err)
	}
	if _, _, err := v.Read("../escape"); err == nil {
		t.Errorf("Read accepted an id that is not a package id")
	}
}

func TestAStoredSequenceIsReadOnly(t *testing.T) {
	v := open(t)
	if _, err := v.Save(id, strings.NewReader("ACGT")); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(v.Path(id))
	if err != nil {
		t.Fatal(err)
	}
	// 0o400: the lab's user may read it; nobody may write it. A program
	// that opens it for writing by mistake is refused by the system.
	if mode := info.Mode().Perm(); mode != 0o400 {
		t.Errorf("mode = %o, want 400 (read-only)", mode)
	}
	if file, err := os.OpenFile(v.Path(id), os.O_WRONLY, 0); err == nil {
		file.Close()
		t.Errorf("the stored sequence could be opened for writing")
	}

	// Storing the same package again (a repeated approval) still works: the
	// file is replaced as a whole, not written into.
	if _, err := v.Save(id, strings.NewReader("ACGTACGT")); err != nil {
		t.Errorf("storing again failed: %v", err)
	}
}

func TestDeleteRemovesTheSequenceAndOnlyThatOne(t *testing.T) {
	v := open(t)
	const doomed = "11111111-1111-4111-8111-111111111111"
	const kept = "22222222-2222-4222-8222-222222222222"
	for _, id := range []string{doomed, kept} {
		if _, err := v.Save(id, strings.NewReader(">strand_000001\nACGT\n")); err != nil {
			t.Fatal(err)
		}
	}

	// The file is read-only (see Save). Deleting is allowed all the same:
	// removing a name from a folder is a change to the folder, not the file.
	if err := v.Delete(doomed); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}

	items, err := v.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].PackageID != kept {
		t.Errorf("the vault holds %+v, want only %s", items, kept)
	}
}

func TestDeletingASequenceThatIsNotThereIsNotAnError(t *testing.T) {
	v := open(t)

	// "Make sure it is gone" is true already. The lab may be asked twice.
	if err := v.Delete("11111111-1111-4111-8111-111111111111"); err != nil {
		t.Errorf("Delete of a missing sequence failed: %v", err)
	}
}

func TestDeleteRefusesAnythingThatIsNotAPackageID(t *testing.T) {
	v := open(t)
	outside := filepath.Join(filepath.Dir(v.Dir()), "outside.fasta")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, id := range []string{"", "../outside", "..", "a/b", "*"} {
		if err := v.Delete(id); err == nil {
			t.Errorf("Delete(%q) was accepted", id)
		}
	}
	if _, err := os.Stat(outside); err != nil {
		t.Errorf("a file outside the vault was touched: %v", err)
	}
}

func TestTheListSaysHowManyStrandsEachSequenceHas(t *testing.T) {
	v := open(t)
	const id = "11111111-1111-4111-8111-111111111111"
	if _, err := v.Save(id, strings.NewReader(">strand_000001\nACGT\n>strand_000002\nTTGA\n>strand_000003\nGGCC\n")); err != nil {
		t.Fatal(err)
	}

	// Twice: the second listing answers from what the first one counted.
	for range 2 {
		items, err := v.List()
		if err != nil {
			t.Fatal(err)
		}
		if len(items) != 1 || items[0].Strands != 3 {
			t.Fatalf("items = %+v, want one sequence of 3 strands", items)
		}
	}

	// A sequence stored again under the same id is counted again.
	if _, err := v.Save(id, strings.NewReader(">strand_000001\nACGT\n")); err != nil {
		t.Fatal(err)
	}
	items, _ := v.List()
	if len(items) != 1 || items[0].Strands != 1 {
		t.Errorf("after storing again: %+v, want 1 strand", items)
	}
}
