// Package codec runs the codec program inside the lab. The lab uses one
// command of it: `corrupt`, which copies a sequence while replacing a share
// of its letters. That is how this simulated lab imitates the errors a real
// sequencing machine makes when it reads DNA.
//
// The lab has its own Go module and shares no Go code with the platform, so
// this small runner is the lab's own. What the two sides do share is the
// codec program itself, built once and copied into both images.
package codec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Runner knows where the codec program is and how long it may run.
type Runner struct {
	Path    string        // "codec" to find it on the PATH, or a full path
	Timeout time.Duration // the longest one run may take
}

// Corrupt runs `codec corrupt <in> <out> --rate <rate> --seed <seed>`.
//
// The program only READS in and only WRITES out. rate is a share of 1 (0.04
// is 4%). The same in, rate and seed always give the same out.
func (r Runner) Corrupt(ctx context.Context, in, out string, rate float64, seed uint32) error {
	ctx, cancel := context.WithTimeout(ctx, r.Timeout)
	defer cancel()

	// Arguments are passed as a list, with no shell in between.
	// FormatFloat with -1 writes the shortest text that reads back as the
	// same number: 0.04, not 0.040000000000000001.
	cmd := exec.CommandContext(ctx, r.Path, "corrupt", in, out,
		"--rate", strconv.FormatFloat(rate, 'f', -1, 64),
		"--seed", strconv.FormatUint(uint64(seed), 10))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.WaitDelay = 2 * time.Second

	err := cmd.Run()
	if err == nil {
		return nil
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return errors.New("the codec took too long and was stopped")
	}
	if printed := strings.TrimSpace(stderr.String()); printed != "" {
		return fmt.Errorf("the codec failed: %s", printed)
	}
	return fmt.Errorf("run %s: %w", r.Path, err)
}
