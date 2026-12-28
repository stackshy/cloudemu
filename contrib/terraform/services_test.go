package terraform_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// servicesWithoutFixture lists the snapshot keys no fixture writes, one per
// line as key, class, issue and reason. It only shrinks
// (TestGuardRatchetsOnlyShrink), so a new service comes with a fixture.
const servicesWithoutFixture = "testdata/services_without_fixture.txt"

// TestGuardServicesHaveTerraform holds every snapshot key to a real Terraform
// lifecycle: a row of lifecycleRows names it in Services, or it has a line in
// servicesWithoutFixture. The snapshot-restore step proves that a row's
// fixture writes the keys the row names.
func TestGuardServicesHaveTerraform(t *testing.T) {
	root, err := servetest.RepoRoot()
	if err != nil {
		t.Fatal(err)
	}

	keys := textLines(t, filepath.Join(root, "persist", "testdata", "snapshot_keys.golden"))

	for _, p := range serviceProblems(keys, lifecycleRows(), textLines(t, servicesWithoutFixture)) {
		t.Error(p)
	}
}

func textLines(t *testing.T, path string) []string {
	t.Helper()

	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	return strings.FieldsFunc(string(b), func(r rune) bool { return r == '\n' })
}

// serviceProblems reports each key that neither a row nor a line of listed
// names, each line a row makes stale, and each name that is no key.
func serviceProblems(keys []string, rows []lifecycleRow, listed []string) []string {
	var out []string

	inRow := map[string]string{}

	for i := range rows {
		for _, k := range rows[i].Services {
			inRow[k] = rows[i].Name

			if !slices.Contains(keys, k) {
				out = append(out, fmt.Sprintf("row %s: %s is no key of persist/testdata/snapshot_keys.golden", rows[i].Name, k))
			}
		}

		if len(rows[i].Services) > 0 && !slices.Contains(rows[i].steps(backendServe), stepSnapshotRestore) {
			out = append(out, fmt.Sprintf("row %s names Services and does not run %s, which checks them", rows[i].Name, stepSnapshotRestore))
		}
	}

	inList := map[string]bool{}

	for _, l := range listed {
		k, _, _ := strings.Cut(l, "\t")
		inList[k] = true

		switch {
		case !slices.Contains(keys, k):
			out = append(out, fmt.Sprintf("%s: %s is no key of persist/testdata/snapshot_keys.golden", servicesWithoutFixture, k))
		case inRow[k] != "":
			out = append(out, fmt.Sprintf("%s: row %s writes %s now, remove the line", servicesWithoutFixture, inRow[k], k))
		}
	}

	for _, k := range keys {
		if inRow[k] == "" && !inList[k] {
			out = append(out, fmt.Sprintf("no Terraform fixture writes snapshot key %s: add a resource of the service to a fixture and the key "+
				"to the Services of its row", k))
		}
	}

	return out
}

func TestServicesHaveTerraformCatches(t *testing.T) {
	keys := []string{"aws/a", "aws/b", "aws/c"}
	row := func(steps []step, services ...string) []lifecycleRow {
		return []lifecycleRow{{Name: "r", Services: services, Steps: steps}}
	}

	for name, tc := range map[string]struct {
		rows   []lifecycleRow
		listed []string
		want   string
	}{
		"complete":     {row(nil, "aws/a", "aws/b"), []string{"aws/c\tdrift\t-\tno fixture"}, ""},
		"new-service":  {row(nil, "aws/a", "aws/b"), nil, "writes snapshot key aws/c"},
		"stale-line":   {row(nil, "aws/a", "aws/b", "aws/c"), []string{"aws/c\tdrift\t-\tx"}, "row r writes aws/c now"},
		"unknown-key":  {row(nil, "aws/a", "aws/b", "aws/c", "aws/d"), nil, "aws/d is no key"},
		"unknown-line": {row(nil, "aws/a", "aws/b", "aws/c"), []string{"aws/d\tdrift\t-\tx"}, "aws/d is no key"},
		"unchecked":    {row([]step{stepInit, stepApply}, "aws/a", "aws/b", "aws/c"), nil, "does not run snapshot-restore"},
	} {
		t.Run(name, func(t *testing.T) {
			got := serviceProblems(keys, tc.rows, tc.listed)

			if tc.want == "" && len(got) > 0 || tc.want != "" && (len(got) != 1 || !strings.Contains(got[0], tc.want)) {
				t.Fatalf("problems = %q, want %q", got, tc.want)
			}
		})
	}
}
