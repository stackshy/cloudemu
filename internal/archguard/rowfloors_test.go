package archguard

import (
	"fmt"
	"maps"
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
// A row or test may go only when the base branch's internal/archguard/RULES.md lists
// it under "Owner-approved test removals".
func TestGuardRowFloorsOnlyRise(t *testing.T) {
	root, base := baseRevision(t)

	doc := baseRules(t, root, base)

	approved, err := removalRows(doc)
	if err != nil {
		t.Fatalf("%s at %s: %v", servetest.RulesDoc, base, err)
	}

	// The commit this change starts from: a test the base branch gained since is
	// not one the change removed.
	start := strings.TrimSpace(git(t, root, "merge-base", base, "HEAD"))

	report := func(t *testing.T, lost []string) {
		t.Helper()

		for _, p := range lost {
			t.Errorf("%s, compared with %s. Bring it back: a change may not remove a test or row to get green. If it has to go, ask the "+
				"owner to add it to %q in %s on the base branch first", p, base, removalSection, servetest.RulesDoc)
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
		t.Fatalf("%s on the base branch: %v", rowsFile, err)
	}

	head, err := readRows(filepath.Join(root, rowsFile))
	if err != nil {
		t.Fatal(err)
	}

	for _, p := range loweredFloors(baseRows, head, withInherited(baseRows, readRowLists(t, root))) {
		t.Errorf("%s: %s, compared with the base branch", rowsFile, p)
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

// withInherited adds to the list of each nightly step the cmd/cloudemu rows of the
// Real-user step it runs again, which runcheck wants from it too (listedRows).
func withInherited(floors map[string]int, lists map[string][]string) map[string][]string {
	out := maps.Clone(lists)

	for key := range floors {
		of, nightly := strings.CutPrefix(key, "nightly-")
		if !nightly {
			continue
		}

		again := slices.DeleteFunc(slices.Clone(lists["realuser-"+of]), func(r string) bool { return !strings.HasPrefix(r, "cmd/cloudemu:") })
		rows := slices.Concat(lists[key], again)
		slices.Sort(rows)
		out[key] = slices.Compact(rows)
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
	nightly := map[string]int{"nightly-image/aws": 9}
	again := withInherited(nightly, map[string][]string{
		"realuser-image/aws": {"cmd/cloudemu:TestA", "cmd/cloudemu:TestB", "internal/servetest:TestC"},
		"nightly-image/aws":  {"cmd/cloudemu:TestB", "cmd/cloudemu:TestD"},
	})

	if got := loweredFloors(nightly, map[string]int{"nightly-image/aws": 3}, again); len(got) > 0 {
		t.Errorf("a nightly minimum may go down to its rows and those it runs again: %v", got)
	}

	if got := loweredFloors(nightly, map[string]int{"nightly-image/aws": 2}, again); len(got) != 1 {
		t.Errorf("a nightly minimum below the rows it runs passes: %v", got)
	}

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
