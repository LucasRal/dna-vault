package station

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"dna-vault/lab/internal/platform"
)

// THE PRINT SIMULATION
//
// A real lab "prints" DNA: a synthesis machine builds each strand letter by
// letter, and that takes time. Here a write is a file copy and takes
// milliseconds, which shows nothing on a screen. With LAB_PRINT_DURATION
// set, the copy is slowed down to that duration and the page shows how many
// strands have gone through.
//
// It is a pace and a counter, nothing more. The bytes are not touched, and
// the vault still stores all or nothing (see vault.Save): the sequence takes
// its place only after the last strand.

// printChunk is how many bytes pass between two looks at the clock. Small
// enough for the count to move a few strands at a time.
const printChunk = 512

// printer is a design being read strand by strand.
//
// GO (wrapping a reader): io.Reader is one method, Read. A type that holds a
// reader and has its own Read can stand wherever a reader is expected, and
// do something on the way through. vault.Save does not know it is there.
type printer struct {
	src      io.Reader
	total    int           // strands expected, from the job
	duration time.Duration // how long the whole print should take
	pause    func(time.Duration) error
	onStrand func(printed int)
	now      func() time.Time

	started     time.Time
	printed     int
	atLineStart bool
}

func newPrinter(src io.Reader, total int, duration time.Duration, pause func(time.Duration) error, onStrand func(int)) *printer {
	return &printer{
		src: src, total: total, duration: duration, pause: pause, onStrand: onStrand,
		now: time.Now, atLineStart: true,
	}
}

// Read passes on up to printChunk bytes, counts the strands that began in
// them, and waits if the print is ahead of its schedule.
func (p *printer) Read(buf []byte) (int, error) {
	if p.started.IsZero() {
		p.started = p.now()
	}
	if len(buf) > printChunk {
		buf = buf[:printChunk]
	}
	n, err := p.src.Read(buf)
	// A strand begins with its title line: ">" at the start of a line.
	for _, c := range buf[:n] {
		if p.atLineStart && c == '>' {
			p.printed++
		}
		p.atLineStart = c == '\n'
	}
	if n > 0 && p.onStrand != nil {
		p.onStrand(p.printed)
	}
	if n > 0 && p.duration > 0 && p.total > 0 && p.pause != nil {
		// Where the clock should be once this many strands are printed.
		done := min(p.printed, p.total)
		due := time.Duration(int64(p.duration) * int64(done) / int64(p.total))
		if ahead := due - p.now().Sub(p.started); ahead > 0 {
			if pauseErr := p.pause(ahead); pauseErr != nil {
				return n, pauseErr
			}
		}
	}
	return n, err
}

// sleep waits for d, or stops early with the context's error.
//
// GO (select): it waits on several channels at once and takes whichever is
// ready first. Here: the timer, or the context being cancelled.
func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// setPrinted records how far a print is, for the page.
func (s *Station) setPrinted(jobID string, printed int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if w, found := s.waiting[jobID]; found {
		w.Printed = printed
	}
}

// PREVIEWS

// PreviewStrands is how many strands a preview shows.
const PreviewStrands = 5

// Strand is one strand of a sequence: its title and its letters.
type Strand struct {
	Title   string
	Letters string
}

// Preview is the beginning of a sequence, for the operator to look at.
type Preview struct {
	PackageID string
	FromVault bool // read from the vault; false: the platform's design, not written yet
	Total     int  // strands in the whole sequence
	Strands   []Strand
}

// PreviewJob shows the beginning of the sequence a waiting job is about.
//
// A write job: the design is fetched from the platform, its first strands
// are kept and the connection is closed. Nothing is stored. This runs only
// when the operator clicks Preview: polling never fetches a design.
//
// A read or discard job: the sequence is already in the vault, and the
// preview is read from there.
func (s *Station) PreviewJob(ctx context.Context, jobID string) (Preview, error) {
	job, found := s.job(jobID)
	if !found {
		return Preview{}, ErrNotWaiting
	}
	if job.Kind != "write" {
		return s.PreviewStored(job.PackageID)
	}

	design, err := s.platform.Design(ctx, job.ID)
	if err != nil {
		return Preview{}, fmt.Errorf("fetch the design: %w", err)
	}
	defer design.Close()
	// The total comes from the job: reading the whole design to count it
	// would be a full download for five strands.
	strands, _, err := firstStrands(design, PreviewStrands, false)
	if err != nil {
		return Preview{}, fmt.Errorf("read the design: %w", err)
	}
	return Preview{PackageID: job.PackageID, Total: job.StrandCount, Strands: strands}, nil
}

// PreviewStored shows the beginning of a sequence that is in the vault. It
// asks the platform nothing.
func (s *Station) PreviewStored(packageID string) (Preview, error) {
	stored, _, err := s.vault.Read(packageID)
	if err != nil {
		return Preview{}, err
	}
	defer stored.Close()
	strands, total, err := firstStrands(stored, PreviewStrands, true)
	if err != nil {
		return Preview{}, fmt.Errorf("read the sequence: %w", err)
	}
	return Preview{PackageID: packageID, FromVault: true, Total: total, Strands: strands}, nil
}

// job returns a copy of a waiting job.
func (s *Station) job(jobID string) (platform.Job, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, found := s.waiting[jobID]
	if !found {
		return platform.Job{}, false
	}
	return w.Job, true
}

// firstStrands reads the first `keep` strands of a sequence. With countAll
// it reads on to the end and returns the number of strands; without, it
// stops as soon as it has enough.
func firstStrands(r io.Reader, keep int, countAll bool) ([]Strand, int, error) {
	// GO (bufio.Scanner): reads a stream one line at a time. A line longer
	// than its buffer is an error, so the limit is raised well above the
	// length of a strand.
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)

	var strands []Strand
	total := 0
	for scanner.Scan() {
		line := scanner.Text()
		if title, isTitle := strings.CutPrefix(line, ">"); isTitle {
			total++
			if total > keep {
				if !countAll {
					break
				}
				continue
			}
			strands = append(strands, Strand{Title: title})
			continue
		}
		// Letters belong to the strand whose title came last, if it is one
		// of those kept.
		if total >= 1 && total <= keep && len(strands) == total {
			strands[total-1].Letters += line
		}
	}
	return strands, total, scanner.Err()
}
