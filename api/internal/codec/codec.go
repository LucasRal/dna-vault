// Package codec runs the Rust codec program. The codec is a separate
// command-line program on purpose: the worker only starts it and reads its
// exit code, exactly as a person would from a shell.
package codec

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"time"
)

// Error is a failure of the codec itself: it ran and said no, or it ran for
// too long. It means the file could not be processed.
//
// It is different from "the program could not be started", which is our
// set-up being wrong and is returned as an ordinary error.
//
// GO (custom errors): any type with an `Error() string` method is an error.
// Giving ours fields lets the caller read the exit code and the stderr, after
// recognising it with errors.As.
type Error struct {
	ExitCode int
	Stderr   string
	TimedOut bool
}

func (e *Error) Error() string {
	if e.TimedOut {
		return "the codec timed out"
	}
	return fmt.Sprintf("the codec exited with code %d: %s", e.ExitCode, e.Stderr)
}

// Runner knows where the codec program is and how long it may run.
type Runner struct {
	Path    string        // "codec" to find it on the PATH, or a full path
	Timeout time.Duration // the longest one run may take
}

// Encode runs `codec encode <in> <out>`.
func (r Runner) Encode(ctx context.Context, in, out string) error {
	return r.run(ctx, "encode", in, out)
}

// Decode runs `codec decode <in> <out>`. The codec repairs what it can and
// checks its own embedded checksum; if it cannot give back the exact bytes it
// exits with an error and writes no output file.
func (r Runner) Decode(ctx context.Context, in, out string) error {
	return r.run(ctx, "decode", in, out)
}

// Report is what the codec says about a decode, read from the JSON file that
// `codec decode --report` writes: three counts, never a byte of the file.
type Report struct {
	Blocks         int `json:"blocks"`          // blocks of 255 bytes in the sequence
	CorrectedBytes int `json:"corrected_bytes"` // wrong bytes found and corrected
	FailedBlocks   int `json:"failed_blocks"`   // blocks beyond repair
}

// DecodeWithReport runs `codec decode <in> <out> --report <file>` and returns
// the report next to the usual error.
//
// The codec writes its report on success AND on failure, so a *Error can come
// with a report: that is how a failed recovery can say "446 of 524 blocks
// could not be repaired". The report is nil if the codec wrote none (it did
// not get that far, or did not run).
func (r Runner) DecodeWithReport(ctx context.Context, in, out string) (*Report, error) {
	reportPath := out + ".report.json"
	runErr := r.run(ctx, "decode", in, out, "--report", reportPath)

	// The report is extra information: if it cannot be read, the outcome of
	// the decode (runErr) still stands on its own.
	text, err := os.ReadFile(reportPath)
	if err != nil {
		return nil, runErr
	}
	var report Report
	if err := json.Unmarshal(text, &report); err != nil {
		return nil, runErr
	}
	return &report, runErr
}

// run starts the program with the given arguments and waits for it.
func (r Runner) run(ctx context.Context, args ...string) error {
	// The run gets its own deadline. If the surrounding context is cancelled
	// first, that stops it too.
	ctx, cancel := context.WithTimeout(ctx, r.Timeout)
	defer cancel()

	// GO (os/exec): exec.CommandContext prepares a program to run. The
	// arguments are passed as a list, each one separately. No shell is
	// involved, so a strange file name can never be read as a command: there
	// is nothing to inject into.
	//
	// The context is what makes the timeout real: when it expires, Go kills
	// the process.
	cmd := exec.CommandContext(ctx, r.Path, args...)

	// Capture what the program prints on stderr into memory. A bytes.Buffer
	// is an io.Writer, which is all cmd.Stderr asks for.
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	// If the process ignores the kill, do not wait for it forever.
	cmd.WaitDelay = 2 * time.Second

	// Run starts the program and waits for it to finish.
	err := cmd.Run()
	if err == nil {
		return nil
	}

	// Why did it fail? Three different cases.

	// 1. Our deadline passed and Go killed it.
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return &Error{ExitCode: -1, Stderr: stderr.String(), TimedOut: true}
	}

	// 2. It ran and exited with a code other than 0. *exec.ExitError is the
	// error type for exactly that.
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return &Error{ExitCode: exitErr.ExitCode(), Stderr: stderr.String()}
	}

	// 3. It never ran: the program is missing, or not executable, or the
	// surrounding context was cancelled. Not the file's fault.
	return fmt.Errorf("run %s: %w", r.Path, err)
}
