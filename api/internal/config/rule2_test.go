package config

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Rule 2: the lab always calls the platform; the platform never calls the lab.
//
// The strongest way to keep that rule is to make it impossible: the platform
// cannot call an address it was never given. This test reads every Go source
// file of the api module (the API and the worker) and fails if any of them
// names a setting or an address that would let it find the lab.

// A quoted, upper-case name containing LAB, which is how a setting is read:
// getenv("LAB_URL").
var labSetting = regexp.MustCompile(`"[A-Z0-9_]*LAB[A-Z0-9_]*"`)

// A network address of the lab: a URL whose host is "lab", or "lab:<port>".
var labAddress = regexp.MustCompile(`(?i)://lab\b|\blab:[0-9]+`)

// LAB_TOKEN is the one lab setting the platform holds. It is a secret the
// platform CHECKS on requests the lab makes; it says nothing about where the
// lab is.
var allowedLabSettings = map[string]bool{`"LAB_TOKEN"`: true}

func TestThePlatformHasNoWayToFindTheLab(t *testing.T) {
	const moduleRoot = "../.." // this file is in api/internal/config
	checked := 0

	// WalkDir visits every file under a folder and calls the function for each.
	err := filepath.WalkDir(moduleRoot, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		// Tests are not part of the running platform (this file itself names
		// what it forbids).
		if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		source, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		checked++

		for _, name := range labSetting.FindAllString(string(source), -1) {
			if !allowedLabSettings[name] {
				t.Errorf("%s reads the setting %s: the platform must not know anything about the lab except its token", path, name)
			}
		}
		if found := labAddress.FindString(string(source)); found != "" {
			t.Errorf("%s contains what looks like the lab's address: %q", path, found)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Guard against the test passing because it looked in the wrong place.
	if checked < 10 {
		t.Fatalf("only %d Go files were checked: is the path to the module wrong?", checked)
	}
}

func TestTheRuleTwoPatternsCatchWhatTheyShould(t *testing.T) {
	for _, bad := range []string{`getenv("LAB_URL")`, `os.Getenv("LAB_ADDR")`, `"OPERATOR_LAB_HOST"`} {
		if !labSetting.MatchString(bad) {
			t.Errorf("the setting pattern misses %s", bad)
		}
	}
	for _, bad := range []string{`"http://lab:8090/jobs"`, `"https://LAB/x"`, `net.Dial("tcp", "lab:8090")`} {
		if !labAddress.MatchString(bad) {
			t.Errorf("the address pattern misses %s", bad)
		}
	}
	for _, fine := range []string{`claimed_by = 'lab'`, `r.Group("/lab", ...)`, `actor "lab"`, `"/lab/jobs/claim"`} {
		if labAddress.MatchString(fine) || labSetting.MatchString(fine) {
			t.Errorf("a pattern wrongly flags %s", fine)
		}
	}
}
