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
