package codec

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// script writes a small shell script that stands in for the codec program.
func script(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake-codec")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCorruptRunsTheProgramWithItsArguments(t *testing.T) {
	// The script writes the arguments it received into the output file.
	runner := Runner{Path: script(t, `echo "$1|$2|$4|$5|$6|$7" > "$3"`), Timeout: 5 * time.Second}
	out := filepath.Join(t.TempDir(), "out.fasta")

	if err := runner.Corrupt(context.Background(), "/vault/in.fasta", out, 0.04, 42); err != nil {
		t.Fatalf("Corrupt failed: %v", err)
	}

	got, _ := os.ReadFile(out)
	if want := "corrupt|/vault/in.fasta|--rate|0.04|--seed|42\n"; string(got) != want {
		t.Errorf("the program was run with %q, want %q", got, want)
	}
}

func TestAFailingProgramReportsWhatItPrinted(t *testing.T) {
	runner := Runner{Path: script(t, `echo "codec: error: cannot read input" >&2; exit 1`), Timeout: 5 * time.Second}

	err := runner.Corrupt(context.Background(), "in", "out", 0.01, 1)

	if err == nil || !strings.Contains(err.Error(), "cannot read input") {
		t.Errorf("err = %v, want the program's own message", err)
	}
}

func TestAProgramThatHangsIsStopped(t *testing.T) {
	runner := Runner{Path: script(t, `sleep 30`), Timeout: 200 * time.Millisecond}

	start := time.Now()
	err := runner.Corrupt(context.Background(), "in", "out", 0.01, 1)

	if err == nil || time.Since(start) > 5*time.Second {
		t.Errorf("err = %v after %v, want an error soon after the timeout", err, time.Since(start))
	}
}
