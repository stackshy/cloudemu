package archguard

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestGuardRowFloorsOnlyRise keeps a change from passing CI with fewer tests
// than the base branch has:
//
//   - floors: every step and leg of rows.txt is still listed, with the same or
//     a higher minimum, or with a minimum that is not below the number of rows
//     its list names;
//   - rows: every row a list of rows/ names is still named, or moved
//     (lostRows);
//   - tests: every test function still exists, or moved or was renamed
//     (lostTests).
//
// A row or test may go only when the base branch's docs/architecture.md lists
// it under "Owner-approved test removals". The Ratchets job runs it with
// CLOUDEMU_RATCHET_BASE set.
func TestGuardRowFloorsOnlyRise(t *testing.T) {
	base := os.Getenv(envRatchetBase)
	if base == "" {
		t.Skipf("%s is not set; the Ratchets CI job compares %s with the base branch", envRatchetBase, rowsFile)
	}

	root, err := servetest.RepoRoot()
	if err != nil {
		t.Fatal(err)
	}

	if out, err := exec.Command("git", "-C", root, "rev-parse", "--verify", "--quiet", base+"^{commit}").CombinedOutput(); err != nil {
		t.Fatalf("%s=%s is not a commit of this checkout (fetch it, or check out with full history): %v %s", envRatchetBase, base, err, out)
	}

	doc, _ := gitShow(t, root, base, servetest.ArchitectureDoc)

	approved, err := removalRows(doc)
	if err != nil {
		t.Fatalf("%s at %s: %v", servetest.ArchitectureDoc, base, err)
	}

	// The commit this change starts from: a test the base branch gained since is
	// not one the change removed.
	start := strings.TrimSpace(git(t, root, "merge-base", base, "HEAD"))

	report := func(t *testing.T, lost []string) {
		t.Helper()

		for _, p := range lost {
			t.Errorf("%s, compared with %s. Bring it back: a change may not remove a test or row to get green. If it has to go, ask the "+
				"owner to add it to %q in %s on the base branch first", p, base, removalSection, servetest.ArchitectureDoc)
		}
	}

	t.Run("floors", func(t *testing.T) { checkFloors(t, root, base) })
	t.Run("rows", func(t *testing.T) { report(t, checkRowLists(t, root, start, approved)) })
	t.Run("tests", func(t *testing.T) {
		if _, ok := gitShow(t, root, start, removedTestsGuard); ok {
			report(t, checkTestFuncs(t, root, start, approved))
		}
	})
}

func checkFloors(t *testing.T, root, base string) {
	t.Helper()

	baseText, ok := gitShow(t, root, base, rowsFile)
	if !ok {
		return
	}

	baseRows, err := parseRowsText(baseText)
	if err != nil {
		t.Fatalf("%s at %s: %v", rowsFile, base, err)
	}

	head, err := readRows(filepath.Join(root, rowsFile))
	if err != nil {
		t.Fatal(err)
	}

	for _, p := range loweredFloors(baseRows, head, readRowLists(t, root)) {
		t.Errorf("%s: %s, compared with %s", rowsFile, p, base)
	}
}

// loweredFloors lists the steps whose minimum was dropped, or went down below
// the number of rows the step's list names.
func loweredFloors(base, head map[string]int, lists map[string][]string) []string {
	var out []string

	for _, key := range slices.Sorted(maps.Keys(base)) {
		switch n, ok := head[key]; {
		case !ok:
			out = append(out, fmt.Sprintf("%s (minimum %d) was dropped", key, base[key]))
		case n < base[key] && (n < len(lists[key]) || len(lists[key]) == 0):
			out = append(out, fmt.Sprintf("the minimum of %s went down from %d to %d, and its list names %d rows", key, base[key], n,
				len(lists[key])))
		}
	}

	return out
}

// parseRowsText reads rows.txt text: "<step>/<leg> <minimum>" lines.
func parseRowsText(text string) (map[string]int, error) {
	out := map[string]int{}

	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		var (
			key string
			n   int
		)

		if _, err := fmt.Sscanf(line, "%s %d", &key, &n); err != nil {
			return nil, fmt.Errorf("%q: %w", line, err)
		}

		out[key] = n
	}

	return out, nil
}

func TestRowFloorsOnlyRiseCatches(t *testing.T) {
	base := map[string]int{"realuser-binary/aws": 244, "realuser-image/aws": 222}
	lists := map[string][]string{"realuser-image/aws": {"cmd/cloudemu:TestA", "cmd/cloudemu:TestB"}}

	for name, tc := range map[string]struct {
		head map[string]int
		want string
	}{
		"same":       {map[string]int{"realuser-binary/aws": 244, "realuser-image/aws": 222}, ""},
		"raised":     {map[string]int{"realuser-binary/aws": 250, "realuser-image/aws": 222, "terraform/oci": 10}, ""},
		"lowered":    {map[string]int{"realuser-binary/aws": 1, "realuser-image/aws": 222}, "went down from 244 to 1"},
		"to-list":    {map[string]int{"realuser-binary/aws": 244, "realuser-image/aws": 2}, ""},
		"below-list": {map[string]int{"realuser-binary/aws": 244, "realuser-image/aws": 1}, "went down from 222 to 1, and its list names 2 rows"},
		"dropped":    {map[string]int{"realuser-binary/aws": 244}, "realuser-image/aws (minimum 222) was dropped"},
	} {
		t.Run(name, func(t *testing.T) {
			got := strings.Join(loweredFloors(base, tc.head, lists), "\n")
			if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
				t.Fatalf("loweredFloors = %q, want %q", got, tc.want)
			}
		})
	}
}
