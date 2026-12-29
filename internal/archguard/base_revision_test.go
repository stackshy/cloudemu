package archguard

import (
	"fmt"
	"go/ast"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// envRatchetBase names the branch the guards of baseGuards compare the
// checkout with: in CI, the base branch of the pull request.
const envRatchetBase = "CLOUDEMU_RATCHET_BASE"

// baseGuards lists the guards that compare the checkout with the base branch.
// They skip in the Test job, whose checkout has no history; the Ratchets job
// runs them.
func baseGuards() []string {
	return []string{"TestGuardCompatCellsOnlyGrow", "TestGuardDeferralsOwnerApproved", "TestGuardGuardsOnlyGrow",
		"TestGuardLintConfigOnlyGrows", "TestGuardRatchetsOnlyShrink", "TestGuardRowFloorsOnlyRise"}
}

// baseRevision returns the repository root and the commit the checkout is
// compared with, or skips the test when CLOUDEMU_RATCHET_BASE is not set.
func baseRevision(t *testing.T) (root, rev string) {
	t.Helper()

	base := os.Getenv(envRatchetBase)
	if base == "" {
		t.Skipf("%s is not set; the Ratchets CI job compares the checkout with the base branch", envRatchetBase)
	}

	root, err := servetest.RepoRoot()
	if err != nil {
		t.Fatal(err)
	}

	rev, err = mergeBase(root, base)
	if err != nil {
		t.Fatalf("%s=%s: %v", envRatchetBase, base, err)
	}

	return root, rev
}

// mergeBase returns the last commit of base that the checkout contains. What
// landed on base later is not a change of this branch, so a guard or a fix
// that others merged meanwhile does not count against it. Merging base in
// moves the commit forward.
func mergeBase(root, base string) (string, error) {
	out, err := exec.Command("git", "-C", root, "merge-base", base, "HEAD").Output()
	if err != nil {
		return "", fmt.Errorf("the checkout shares no commit with it (fetch it, or check out with full history): %w", err)
	}

	return strings.TrimSpace(string(out)), nil
}

// gitShow returns a file at rev, or false when rev does not have it.
func gitShow(t *testing.T, root, rev, path string) (string, bool) {
	t.Helper()

	if err := exec.Command("git", "-C", root, "cat-file", "-e", rev+":"+path).Run(); err != nil {
		return "", false
	}

	out, err := exec.Command("git", "-C", root, "show", rev+":"+path).Output()
	if err != nil {
		t.Fatalf("git show %s:%s: %v", rev, path, err)
	}

	return string(out), true
}

// oldRulesDoc held the tables of servetest.RulesDoc before that file existed.
const oldRulesDoc = "docs/architecture-rules.md"

// baseRules returns the tables the owner merged: servetest.RulesDoc at rev, or
// oldRulesDoc when rev is older than the move of the tables.
func baseRules(t *testing.T, root, rev string) string {
	t.Helper()

	if doc, ok := gitShow(t, root, rev, servetest.RulesDoc); ok {
		return doc
	}

	doc, _ := gitShow(t, root, rev, oldRulesDoc)

	return doc
}

// TestBaseRules proves the old file counts only for a base that does not have
// the new one, and that a base with neither has no tables.
func TestBaseRules(t *testing.T) {
	r := newScratchRepo(t, map[string]string{"a.txt": "a\n"})
	read := func() string { return baseRules(t, r.root, "HEAD") }

	if got := read(); got != "" {
		t.Fatalf("a base without the tables gave %q", got)
	}

	r.write(map[string]string{oldRulesDoc: "old\n"})
	r.commit("old file")

	if got := read(); got != "old\n" {
		t.Fatalf("a base older than the move gave %q, want the old file", got)
	}

	r.write(map[string]string{servetest.RulesDoc: "new\n"})
	r.commit("new file")

	if got := read(); got != "new\n" {
		t.Fatalf("a base with both files gave %q, want the new one", got)
	}
}

// gitPaths runs a git command that prints NUL-separated paths.
func gitPaths(t *testing.T, root string, args ...string) []string {
	t.Helper()

	out, err := exec.Command("git", append([]string{"-C", root}, args...)...).Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}

	return slices.DeleteFunc(strings.Split(string(out), "\x00"), func(p string) bool { return p == "" })
}

// TestBaseGuardsListed keeps baseGuards equal to the guards that call
// baseRevision, so CI runs every one of them where it does not skip.
func TestBaseGuardsListed(t *testing.T) {
	s := repo(t)

	var callers []string

	for _, f := range s.filesWith(t, testFiles(s.files), "baseRevision(t)") {
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || !guardName.MatchString(fn.Name.Name) {
				continue
			}

			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if c, ok := n.(*ast.CallExpr); ok && render(s.fset, c.Fun) == "baseRevision" {
					callers = append(callers, fn.Name.Name)
				}

				return true
			})
		}
	}

	slices.Sort(callers)

	if want := baseGuards(); !slices.Equal(callers, want) {
		t.Fatalf("guards that call baseRevision = %v, baseGuards = %v: list each one, so that the Ratchets CI job runs it", callers, want)
	}
}

// TestMergeBase proves a branch is compared with the commit it left the base
// branch at: a file that landed on the base branch later is no change of the
// branch, and after a merge of the base branch it is part of the comparison.
func TestMergeBase(t *testing.T) {
	r := newScratchRepo(t, map[string]string{"a.txt": "a\n"})
	r.git("branch", "-M", "dev")
	r.git("checkout", "-q", "-b", "feature")
	r.write(map[string]string{"b.txt": "b\n"})
	r.commit("feature")
	r.git("checkout", "-q", "dev")
	r.write(map[string]string{"later.txt": "c\n"})
	r.commit("later")
	r.git("checkout", "-q", "feature")

	has := func(file string) bool {
		rev, err := mergeBase(r.root, "dev")
		if err != nil {
			t.Fatal(err)
		}

		_, ok := gitShow(t, r.root, rev, file)

		return ok
	}

	if !has("a.txt") || has("later.txt") || has("b.txt") {
		t.Fatal("the comparison must start at the commit the branch left dev at")
	}

	r.git("merge", "-q", "--no-edit", "dev")

	if !has("later.txt") || has("b.txt") {
		t.Fatal("after merging dev the comparison must start at the head of dev")
	}

	if _, err := mergeBase(r.root, "gone"); err == nil {
		t.Fatal("a base that does not exist must fail")
	}
}
