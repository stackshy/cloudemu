package archguard

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// deferralApprovalSection is the internal/archguard/RULES.md section whose
// table lists the gaps the owner lets the code keep.
const deferralApprovalSection = "Owner-approved deferrals"

// TestGuardDeferralsOwnerApproved fails a change that leaves a gap the owner
// did not agree to: every row of the Deferrals table has its id in the
// "Owner-approved deferrals" table of the base branch, so a pull request
// cannot approve its own gap. An approval whose gap is closed goes away with
// the gap.
func TestGuardDeferralsOwnerApproved(t *testing.T) {
	root, base := baseRevision(t)

	head, err := os.ReadFile(filepath.Join(root, servetest.RulesDoc))
	if err != nil {
		t.Fatal(err)
	}

	problems, err := deferralProblems(baseRules(t, root, base), string(head))
	if err != nil {
		t.Fatal(err)
	}

	for _, p := range problems {
		t.Error(p)
	}
}

// deferralProblems compares the Deferrals table of headDoc with the approvals
// of baseDoc.
//
// A base branch without the approval table is older than this guard. It
// approves nothing, but it can't list the gaps it already has either. Until it
// has the table, a gap passes when the base branch has its row or when the row
// names its GitHub issue.
func deferralProblems(baseDoc, headDoc string) ([]string, error) {
	gaps, err := servetest.ParseDeferrals(headDoc)
	if err != nil {
		return nil, err
	}

	left, err := approvedDeferrals(headDoc)
	if err != nil {
		return nil, err
	}

	known := map[string]bool{}

	if hasSection(baseDoc, deferralsSection) {
		before, err := servetest.ParseDeferrals(baseDoc)
		if err != nil {
			return nil, fmt.Errorf("the base branch: %w", err)
		}

		for _, d := range before {
			known[d.ID] = true
		}
	}

	started := hasSection(baseDoc, deferralApprovalSection)

	var approved map[string]bool

	if started {
		if approved, err = approvedDeferrals(baseDoc); err != nil {
			return nil, fmt.Errorf("the base branch: %w", err)
		}
	}

	var out []string

	open := map[string]bool{}

	for _, d := range gaps {
		open[d.ID] = true

		if approved[d.ID] || !started && (known[d.ID] || d.GitHub != noGitHubIssue) {
			continue
		}

		out = append(out, fmt.Sprintf("Deferrals row %s: the owner did not approve this gap. Close it, or ask the owner to merge a row for it in %q of %s first.",
			d.ID, deferralApprovalSection, servetest.RulesDoc))
	}

	// An approval is merged before its gap, so only a gap that was there
	// before and is gone now leaves a stale one.
	for id := range left {
		if known[id] && !open[id] {
			out = append(out, fmt.Sprintf("%q row %s: the gap is closed, so remove its approval as well.", deferralApprovalSection, id))
		}
	}

	slices.Sort(out)

	return out, nil
}

const (
	deferralsSection = "Deferrals"
	noGitHubIssue    = "-"
)

// approvedDeferrals reads the ids of the approval table of doc, a revision of
// internal/archguard/RULES.md.
func approvedDeferrals(doc string) (map[string]bool, error) {
	rows, err := servetest.ParseRulesTable(doc, deferralApprovalSection, "Id", "Owner decision")
	if err != nil {
		return nil, err
	}

	out := map[string]bool{}

	for _, r := range rows {
		id := unquote(r[0])

		if !servetest.IsDeferralID(id) || strings.TrimSpace(r[1]) == "" || out[id] {
			return nil, fmt.Errorf("%w: %q row %v: want a Deferrals id, once, and the owner decision", errBadRatchet, deferralApprovalSection, r)
		}

		out[id] = true
	}

	return out, nil
}

// TestDeferralApprovalsWellFormed reads the approval table in the Test job
// too, where the guard skips.
func TestDeferralApprovalsWellFormed(t *testing.T) {
	root, err := servetest.RepoRoot()
	if err != nil {
		t.Fatal(err)
	}

	doc, err := os.ReadFile(filepath.Join(root, servetest.RulesDoc))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := approvedDeferrals(string(doc)); err != nil {
		t.Fatal(err)
	}
}

// TestDeferralsOwnerApprovedCatches proves a gap passes only with an approval
// on the base branch, and that the exception for a base branch without the
// table ends when it has one.
func TestDeferralsOwnerApprovedCatches(t *testing.T) {
	const (
		notApproved = "Deferrals row def-gap: the owner did not approve"
		stale       = "row def-gap: the gap is closed"
	)

	gaps := func(github string) string {
		doc := "## Deferrals\n\n| Id | Issue | What | Where | Why | Fix locus | GitHub |\n|---|---|---|---|---|---|---|\n"
		if github == "" {
			return doc
		}

		return doc + "| def-gap | - | what | a.go:1 | why | there | " + github + " |\n"
	}
	table := func(rows string) string {
		return "\n## " + deferralApprovalSection + "\n\n| Id | Owner decision |\n|---|---|\n" + rows
	}

	const row = "| `def-gap` | OD-99 |\n"

	for name, tc := range map[string]struct {
		base, head string
		want       string
		bad        bool
	}{
		"empty":                  {base: gaps("") + table(""), head: gaps("") + table("")},
		"new-gap":                {base: gaps("") + table(""), head: gaps("#1") + table(""), want: notApproved},
		"own-approval":           {base: gaps("") + table(""), head: gaps("#1") + table(row), want: notApproved},
		"old-gap-not-approved":   {base: gaps("#1") + table(""), head: gaps("#1") + table(""), want: notApproved},
		"approved":               {base: gaps("") + table(row), head: gaps("-") + table(row)},
		"approval-comes-first":   {base: gaps("") + table(row), head: gaps("") + table(row)},
		"closed":                 {base: gaps("-") + table(row), head: gaps("") + table("")},
		"closed-approval-stays":  {base: gaps("-") + table(row), head: gaps("") + table(row), want: stale},
		"no-table-new-gap":       {base: gaps(""), head: gaps("-") + table(""), want: notApproved},
		"no-table-own-approval":  {base: gaps(""), head: gaps("-") + table(row), want: notApproved},
		"no-table-old-gap":       {base: gaps("-"), head: gaps("-") + table("")},
		"no-table-gap-has-issue": {base: gaps(""), head: gaps("#1") + table("")},
		"no-deferrals-at-all":    {base: "# Docs\n", head: gaps("-") + table(""), want: notApproved},
		"head-without-table":     {base: gaps("") + table(""), head: gaps(""), bad: true},
		"no-decision":            {base: gaps("") + table("| def-gap |  |\n"), head: gaps("-") + table(""), bad: true},
		"no-deferral-id":         {base: gaps("") + table("| gap | OD-99 |\n"), head: gaps("-") + table(""), bad: true},
		"twice":                  {base: gaps("") + table(row+row), head: gaps("-") + table(""), bad: true},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := deferralProblems(tc.base, tc.head)
			if (err != nil) != tc.bad {
				t.Fatalf("err = %v, want an error: %t", err, tc.bad)
			}

			if text := strings.Join(got, "\n"); (tc.want == "") != (text == "") || !strings.Contains(text, tc.want) {
				t.Errorf("problems = %q, want %q", got, tc.want)
			}
		})
	}
}
