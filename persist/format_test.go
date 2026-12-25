package persist_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/persist"
)

// formatKeys records every key path and JSON type of the golden state
// (cmd/cloudemu/testdata/state_golden.json) under a "formatVersion: N" header.
const formatKeys = "testdata/format_keys.golden"

// TestGuardFormatBump holds the snapshot layout to FormatVersion: while
// persist.FormatVersion equals the recorded version, every recorded key path
// must still be in the golden state with the same JSON type. Removing or
// retyping one needs a FormatVersion bump; added paths pass. -update, a step
// of the golden tool, rewrites the file from the golden state.
func TestGuardFormatBump(t *testing.T) {
	golden, err := os.ReadFile(filepath.Join("..", "cmd", "cloudemu", "testdata", "state_golden.json"))
	if err != nil {
		t.Fatal(err)
	}

	paths, err := servetest.KeyPaths(golden)
	if err != nil {
		t.Fatalf("state_golden.json: %v", err)
	}

	if *updateKeys {
		body := fmt.Sprintf("formatVersion: %d\n%s\n", persist.FormatVersion, strings.Join(paths, "\n"))
		if err := os.WriteFile(formatKeys, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	recorded, version := readFormatKeys(t)

	if version == persist.FormatVersion {
		for _, p := range recorded {
			if _, found := slices.BinarySearch(paths, p); !found {
				t.Errorf("%s: key path %q is gone or retyped while FormatVersion is %d: bump FormatVersion and regenerate",
					formatKeys, p, version)
			}
		}
	}
}

func readFormatKeys(t *testing.T) (paths []string, version int) {
	t.Helper()

	b, err := os.ReadFile(formatKeys)
	if err != nil {
		t.Fatal(err)
	}

	head, rest, _ := strings.Cut(string(b), "\n")

	v, ok := strings.CutPrefix(head, "formatVersion: ")
	if !ok {
		t.Fatalf("%s: first line %q, want \"formatVersion: N\"", formatKeys, head)
	}

	version, err = strconv.Atoi(v)
	if err != nil {
		t.Fatalf("%s: %v", formatKeys, err)
	}

	paths = strings.Split(strings.TrimSuffix(rest, "\n"), "\n")
	if !slices.IsSorted(paths) {
		t.Fatalf("%s: key paths must be sorted", formatKeys)
	}

	return paths, version
}
