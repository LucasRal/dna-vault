package codec

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// script writes a small shell script that stands in for the codec program,
// and returns its path. The real program is tested in the codec/ folder and in
// the end-to-end run; here we test how the worker runs a program.
func script(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake-codec")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestEncodeRunsTheProgramWithItsArguments(t *testing.T) {
	// The script checks its first argument and copies input to output.
	runner := Runner{Path: script(t, `[ "$1" = encode ] || exit 9; cp "$2" "$3"`), Timeout: 5 * time.Second}
	dir := t.TempDir()
	in, out := filepath.Join(dir, "in.bin"), filepath.Join(dir, "out.fasta")
	if err := os.WriteFile(in, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := runner.Encode(context.Background(), in, out); err != nil {
		t.Fatalf("Encode failed: %v", err)
	}

	got, err := os.ReadFile(out)
	if err != nil || string(got) != "data" {
		t.Errorf("output = %q, %v; want the program to have run with encode <in> <out>", got, err)
	}
}

func TestAFailingProgramGivesItsExitCodeAndStderr(t *testing.T) {
	runner := Runner{Path: script(t, `echo "codec: error: something broke" >&2; exit 1`), Timeout: 5 * time.Second}

	err := runner.Encode(context.Background(), "in", "out")

	// errors.As: "is this one of our codec errors? If so, give it to me."
	var codecErr *Error
	if !errors.As(err, &codecErr) {
		t.Fatalf("err = %v, want a *codec.Error", err)
	}
	if codecErr.ExitCode != 1 || !strings.Contains(codecErr.Stderr, "something broke") || codecErr.TimedOut {
		t.Errorf("unexpected error: %+v", codecErr)
	}
}

func TestAProgramThatHangsIsStoppedAtTheTimeout(t *testing.T) {
	runner := Runner{Path: script(t, `sleep 30`), Timeout: 200 * time.Millisecond}

	start := time.Now()
	err := runner.Encode(context.Background(), "in", "out")

	var codecErr *Error
	if !errors.As(err, &codecErr) || !codecErr.TimedOut {
		t.Fatalf("err = %v, want a *codec.Error that timed out", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("Encode took %v: the program was not stopped", elapsed)
	}
}

func TestAMissingProgramIsNotACodecFailure(t *testing.T) {
	runner := Runner{Path: filepath.Join(t.TempDir(), "no-such-program"), Timeout: time.Second}

	err := runner.Encode(context.Background(), "in", "out")

	// The program could not even start: that is our set-up being wrong, not
	// the file being bad, so it must not be reported as a codec failure.
	var codecErr *Error
	if err == nil || errors.As(err, &codecErr) {
		t.Errorf("err = %v, want an ordinary error, not a *codec.Error", err)
	}
}

func TestDecodeWithReportReadsTheReportOnSuccess(t *testing.T) {
	// The script checks its arguments, copies input to output and writes a
	// report where --report says.
	runner := Runner{Path: script(t, `[ "$1" = decode ] && [ "$4" = --report ] || exit 9
cp "$2" "$3"; echo '{"blocks":524,"corrected_bytes":5120,"failed_blocks":0}' > "$5"`), Timeout: 5 * time.Second}
	dir := t.TempDir()
	in, out := filepath.Join(dir, "in.fasta"), filepath.Join(dir, "out.bin")
	if err := os.WriteFile(in, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}

	report, err := runner.DecodeWithReport(context.Background(), in, out)

	if err != nil {
		t.Fatalf("DecodeWithReport failed: %v", err)
	}
	if report == nil || *report != (Report{Blocks: 524, CorrectedBytes: 5120, FailedBlocks: 0}) {
		t.Errorf("report = %+v", report)
	}
}

func TestDecodeWithReportReadsTheReportOnFailureToo(t *testing.T) {
	runner := Runner{Path: script(t, `echo '{"blocks":524,"corrected_bytes":1310,"failed_blocks":446}' > "$5"
echo "codec: error: too many errors" >&2; exit 1`), Timeout: 5 * time.Second}
	dir := t.TempDir()

	report, err := runner.DecodeWithReport(context.Background(), filepath.Join(dir, "in"), filepath.Join(dir, "out"))

	var codecErr *Error
	if !errors.As(err, &codecErr) || codecErr.ExitCode != 1 {
		t.Fatalf("error = %v, want a codec error with exit code 1", err)
	}
	if report == nil || report.FailedBlocks != 446 {
		t.Errorf("report = %+v, want the report of the failed decode", report)
	}
}

func TestDecodeWithReportToleratesAMissingReport(t *testing.T) {
	runner := Runner{Path: script(t, `echo "codec: error: not a FASTA file" >&2; exit 1`), Timeout: 5 * time.Second}
	dir := t.TempDir()

	report, err := runner.DecodeWithReport(context.Background(), filepath.Join(dir, "in"), filepath.Join(dir, "out"))

	var codecErr *Error
	if !errors.As(err, &codecErr) || report != nil {
		t.Errorf("report = %+v, error = %v; want no report and the codec error", report, err)
	}
}
