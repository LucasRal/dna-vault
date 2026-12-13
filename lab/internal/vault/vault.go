// Package vault is where the lab keeps the DNA sequences: one FASTA file per
// package, in one folder. In a real lab this would be a freezer; here it is a
// Docker volume that only the lab's container mounts.
package vault

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// A package id is a UUID in lower case. Anything else is refused.
//
// The id comes from the platform, and it becomes a file name. The lab does not
// trust the platform with that: an id such as "../../etc/passwd" must never
// reach the file system. Checking the exact shape is simpler and safer than
// trying to list every dangerous character.
var packageID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

const extension = ".fasta"

// Vault is a folder of sequences.
type Vault struct {
	dir string

	// Counting the strands of a sequence means reading the whole file, and
	// the operator page lists the vault every few seconds. A stored file
	// never changes (see Save), so each count is done once and kept, with
	// the size and the time of the file it was made for.
	mu     sync.Mutex
	counts map[string]counted // by package id; protected by mu
}

type counted struct {
	size    int64
	stored  time.Time
	strands int
}

// Item is one stored sequence.
type Item struct {
	PackageID string
	Size      int64
	Strands   int // how many strands the sequence has
	StoredAt  time.Time
}

// Open returns the vault in dir, creating the folder if needed.
func Open(dir string) (*Vault, error) {
	// 0o700: only the lab's own user can enter the folder.
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("open vault: %w", err)
	}
	return &Vault{dir: dir}, nil
}

// Dir returns the vault's folder.
func (v *Vault) Dir() string { return v.dir }

// Path returns where the sequence of a package is, or would be, stored.
func (v *Vault) Path(id string) string {
	return filepath.Join(v.dir, id+extension)
}

// Save stores a design under the package id and returns its size in bytes.
//
// It is all or nothing: the bytes go to a temporary file first, and the file
// only takes its final name once every byte is safely on disk. A download cut
// half-way therefore never leaves half a sequence that looks like a whole one.
func (v *Vault) Save(id string, design io.Reader) (int64, error) {
	if !packageID.MatchString(id) {
		return 0, fmt.Errorf("refusing to store under %q: not a package id", id)
	}

	// CreateTemp makes a new file with a unique name in the vault's folder
	// (same disk, so the rename below is a single atomic step).
	tmp, err := os.CreateTemp(v.dir, ".incoming-*")
	if err != nil {
		return 0, fmt.Errorf("create temp file: %w", err)
	}
	// If anything below fails, the temporary file is removed. After a
	// successful rename it no longer exists under this name and Remove does
	// nothing.
	defer os.Remove(tmp.Name())

	written, err := io.Copy(tmp, design)
	if err != nil {
		tmp.Close()
		return 0, fmt.Errorf("write sequence: %w", err)
	}
	// Sync asks the system to put the bytes on the disk now, not later.
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return 0, fmt.Errorf("write sequence: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return 0, fmt.Errorf("write sequence: %w", err)
	}
	// 0o400: readable by the lab's user, writable by nobody. A stored
	// sequence is never edited in place, and with this mode the system
	// refuses any program that tries, by mistake, to open it for writing.
	// (Storing the package again still works: the rename below replaces the
	// whole file, which is a change to the folder, not to the file.)
	if err := os.Chmod(tmp.Name(), 0o400); err != nil {
		return 0, fmt.Errorf("protect sequence: %w", err)
	}
	if err := os.Rename(tmp.Name(), v.Path(id)); err != nil {
		return 0, fmt.Errorf("store sequence: %w", err)
	}
	return written, nil
}

// Read opens the stored sequence of a package and returns it with its size.
// The caller must Close it.
//
// In this simulated lab, reading is opening the file: every letter comes back
// as it was written (0% errors). The recovery lessons add a reader that
// injects read errors, to imitate real sequencing.
func (v *Vault) Read(id string) (io.ReadCloser, int64, error) {
	if !packageID.MatchString(id) {
		return nil, 0, fmt.Errorf("refusing to read %q: not a package id", id)
	}
	file, err := os.Open(v.Path(id))
	if err != nil {
		// %w keeps the original error inside, so a caller can still ask
		// errors.Is(err, os.ErrNotExist).
		return nil, 0, fmt.Errorf("read sequence: %w", err)
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, 0, fmt.Errorf("read sequence: %w", err)
	}
	return file, info.Size(), nil
}

// Delete removes a package's sequence from the vault. A sequence that is not
// there is not an error: the caller wants it gone, and it is.
//
// The file is read-only (see Save), and it can still be deleted: on a Unix
// system, removing a file changes the FOLDER (one name fewer in its list),
// and it is the folder's permissions that decide.
//
// Like every operation here, it takes a package id and nothing else. The id
// is checked against the same pattern as in Save and Read, so no value can
// name a file outside the vault.
func (v *Vault) Delete(id string) error {
	if !packageID.MatchString(id) {
		return fmt.Errorf("refusing to delete %q: not a package id", id)
	}
	err := os.Remove(v.Path(id))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("delete sequence: %w", err)
	}
	return nil
}

// List returns the stored sequences, newest first.
func (v *Vault) List() ([]Item, error) {
	entries, err := os.ReadDir(v.dir)
	if err != nil {
		return nil, fmt.Errorf("list vault: %w", err)
	}
	var items []Item
	for _, entry := range entries {
		id, isSequence := strings.CutSuffix(entry.Name(), extension)
		if entry.IsDir() || !isSequence || !packageID.MatchString(id) {
			continue // a temp file, or something that is not ours
		}
		info, err := entry.Info()
		if err != nil {
			continue // removed between the listing and now
		}
		items = append(items, Item{
			PackageID: id, Size: info.Size(), StoredAt: info.ModTime(),
			Strands: v.strands(id, info.Size(), info.ModTime()),
		})
	}
	sort.Slice(items, func(a, b int) bool { return items[a].StoredAt.After(items[b].StoredAt) })
	return items, nil
}

// strands returns how many strands a stored sequence has. It counts once per
// stored file: a sequence stored again under the same id has another size
// or time, and is counted again.
func (v *Vault) strands(id string, size int64, stored time.Time) int {
	v.mu.Lock()
	known, found := v.counts[id]
	v.mu.Unlock()
	if found && known.size == size && known.stored.Equal(stored) {
		return known.strands
	}

	file, err := os.Open(v.Path(id))
	if err != nil {
		return 0 // removed since the listing; the next listing will not have it
	}
	defer file.Close()

	// A strand begins with ">" at the start of a line. The file is read in
	// blocks, so a sequence of any size is counted without loading it whole.
	count, lineStart := 0, true
	buf := make([]byte, 64*1024)
	for {
		n, err := file.Read(buf)
		for _, c := range buf[:n] {
			if lineStart && c == '>' {
				count++
			}
			lineStart = c == '\n'
		}
		if err != nil {
			break // io.EOF, or a read error: keep what was counted
		}
	}

	v.mu.Lock()
	if v.counts == nil {
		v.counts = map[string]counted{}
	}
	v.counts[id] = counted{size: size, stored: stored, strands: count}
	v.mu.Unlock()
	return count
}
