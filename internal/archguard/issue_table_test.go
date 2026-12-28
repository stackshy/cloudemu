package archguard

import (
	"bytes"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestGuardIssueTableClosed keeps the issue table of
// internal/archguard/RULES.md closed: an issue is fixed, or a row of the
// Deferrals table says what is left of it and where. Every place a Deferrals
// row names exists. The ids, the statuses and the GitHub column are checked
// where the tables are read, and TestGuardKnownIssueIDs checks the ratchets.
func TestGuardIssueTableClosed(t *testing.T) {
	issues, err := servetest.Issues()
	if err != nil {
		t.Fatal(err)
	}

	deferrals, err := servetest.Deferrals()
	if err != nil {
		t.Fatal(err)
	}

	root, err := servetest.RepoRoot()
	if err != nil {
		t.Fatal(err)
	}

	for _, p := range issueTableProblems(root, issues, deferrals) {
		t.Error(p)
	}
}

func issueTableProblems(root string, issues map[string]servetest.Issue, deferrals []servetest.Deferral) []string {
	var out []string

	explained := map[string]bool{}

	for i := range deferrals {
		d := &deferrals[i]
		explained[d.Issue] = true

		for _, where := range strings.Split(d.Where, ", ") {
			if p := placeProblem(root, where); p != "" {
				out = append(out, fmt.Sprintf("Deferrals row %s: %s", d.ID, p))
			}
		}
	}

	for id, is := range issues {
		if is.Status == servetest.StatusOpen && !explained[id] {
			out = append(out, fmt.Sprintf("issue %s is open, but no Deferrals row says what is left of it", id))
		}
	}

	slices.Sort(out)

	return out
}

// place is one entry of the Where column: a path from the repository root and
// a line.
var place = regexp.MustCompile(`^([^\s:]+):([1-9]\d*)$`) //nolint:gochecknoglobals // a compiled pattern

// placeProblem says why where is no line of a file below root, or "".
func placeProblem(root, where string) string {
	m := place.FindStringSubmatch(where)
	if m == nil || path.IsAbs(m[1]) || path.Clean(m[1]) != m[1] || strings.HasPrefix(m[1], "../") {
		return fmt.Sprintf("Where %q is not <path>:<line>, separated by a comma and a space", where)
	}

	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(m[1])))
	if err != nil {
		return fmt.Sprintf("Where names %s, which is no file", m[1])
	}

	lines := bytes.Count(b, []byte("\n"))
	if len(b) > 0 && b[len(b)-1] != '\n' {
		lines++
	}

	if n, err := strconv.Atoi(m[2]); err != nil || n > lines {
		return fmt.Sprintf("Where names %s, but the file has %d lines", where, lines)
	}

	return ""
}

// TestIssueTableClosedCatches proves an open issue needs a Deferrals row and
// that a row names only lines that exist.
func TestIssueTableClosedCatches(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("one\ntwo"), 0o600); err != nil {
		t.Fatal(err)
	}

	for name, tc := range map[string]struct {
		status, issue, where string
		want                 string
	}{
		"open-with-row":    {servetest.StatusOpen, "A1", "a.go:2", ""},
		"open-without-row": {servetest.StatusOpen, "-", "a.go:1", "issue A1 is open"},
		"fixed":            {servetest.StatusFixed, "-", "a.go:1", ""},
		"fixed-with-row":   {servetest.StatusFixed, "A1", "a.go:1, a.go:2", ""},
		"no-line":          {servetest.StatusFixed, "-", "a.go", "is not <path>:<line>"},
		"a-name":           {servetest.StatusFixed, "-", "a.go:push", "is not <path>:<line>"},
		"line-zero":        {servetest.StatusFixed, "-", "a.go:0", "is not <path>:<line>"},
		"semicolon":        {servetest.StatusFixed, "-", "a.go:1; a.go:2", "is not <path>:<line>"},
		"outside":          {servetest.StatusFixed, "-", "../a.go:1", "is not <path>:<line>"},
		"second-place-bad": {servetest.StatusFixed, "-", "a.go:1, b.go:1", "b.go, which is no file"},
		"past-the-end":     {servetest.StatusFixed, "-", "a.go:3", "the file has 2 lines"},
	} {
		t.Run(name, func(t *testing.T) {
			got := issueTableProblems(root, map[string]servetest.Issue{"A1": {ID: "A1", Status: tc.status}},
				[]servetest.Deferral{{ID: "def-x", Issue: tc.issue, Where: tc.where}})
			if text := strings.Join(got, "\n"); (tc.want == "") != (text == "") || !strings.Contains(text, tc.want) {
				t.Errorf("problems = %q, want %q", got, tc.want)
			}
		})
	}
}
