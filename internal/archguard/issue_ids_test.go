package archguard

import (
	"go/ast"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestGuardKnownIssueIDs keeps every reference to an architecture issue
// pointing at an open row of internal/archguard/RULES.md: the ids in each
// servetest.Gap literal, each debt or lock ratchet line, each line of the
// listener auth guard's known failures and each known catch-all. A Gap, and
// only a Gap, may also name a row of the Deferrals table. It also checks that
// every Deferrals row names an issue that exists. A commit that sets an issue
// fixed or deletes a Deferrals row while a Gap or line still names the id
// fails here.
func TestGuardKnownIssueIDs(t *testing.T) {
	issues, err := servetest.Issues()
	if err != nil {
		t.Fatal(err)
	}

	deferrals, err := servetest.Deferrals()
	if err != nil {
		t.Fatal(err)
	}

	open := func(id string) bool { return issues[id].Status == servetest.StatusOpen }
	openGap := gapIDOpen(open, deferrals)

	s := repo(t)

	var bad []string

	// The harness self-tests run against their own fixture table.
	for _, f := range s.filesWith(t, goFiles(s.files, "internal/servetest/"), "Gap{") {
		for _, ref := range badGapRefs(s, f, openGap) {
			if ref.id == "" {
				bad = append(bad, ref.pos+": Gap.Issues must be a list of string literals")
			} else {
				bad = append(bad, ref.pos+": Gap names "+ref.id+", which is neither an open issue nor a Deferrals row")
			}
		}
	}

	for _, file := range ratchetFiles(t) {
		lines, err := readRatchet(file)
		if err != nil {
			bad = append(bad, err.Error())

			continue
		}

		bad = append(bad, ratchetIssueRefs(file, lines, open)...)
	}

	bad = append(bad, siteIssueRefs(t, s.root, listenerAuthFile, open)...)
	bad = append(bad, siteIssueRefs(t, s.root, servetest.CatchAllFile, open)...)

	for _, d := range deferrals {
		if _, ok := issues[d.Issue]; d.Issue != "-" && !ok {
			bad = append(bad, "Deferrals row "+d.ID+" names "+d.Issue+", which is not in the issue table")
		}
	}

	slices.Sort(bad)

	if len(bad) > 0 {
		t.Errorf("issue references that do not match internal/archguard/RULES.md:\n%s", strings.Join(bad, "\n"))
	}
}

// gapIDOpen reports the ids a Gap may name: the open issues and the rows in
// the Deferrals table now.
func gapIDOpen(open func(string) bool, deferrals []servetest.Deferral) func(string) bool {
	rows := map[string]bool{}
	for _, d := range deferrals {
		rows[d.ID] = true
	}

	return func(id string) bool { return open(id) || rows[id] }
}

// ratchetIssueRefs returns a finding for each debt or lock line that does not
// name an open issue. A Deferrals id is no issue: debt belongs to the issue
// whose closer empties the file.
func ratchetIssueRefs(file string, lines []ratchetLine, open func(string) bool) []string {
	var bad []string

	for _, l := range lines {
		if (l.Class == classDebt || l.Class == classLock) && !open(l.Issue) {
			bad = append(bad, file+": "+l.Path+" names "+l.Issue+", which is not an open issue")
		}
	}

	return bad
}

type issueRef struct{ pos, id string }

// badGapRefs returns the references of every servetest.Gap literal in f that
// open rejects, and those that are not string literals.
func badGapRefs(s *source, f *ast.File, open func(string) bool) []issueRef {
	var out []issueRef

	for _, ref := range gapIssueRefs(s, f) {
		if ref.id == "" || !open(ref.id) {
			out = append(out, ref)
		}
	}

	return out
}

// gapIssueRefs returns the ids of every servetest.Gap literal in f. A
// non-literal Issues value comes back with an empty id.
func gapIssueRefs(s *source, f *ast.File) []issueRef {
	name := importName(f, "github.com/stackshy/cloudemu/v2/internal/servetest")
	if name == "" {
		return nil
	}

	var out []issueRef

	ast.Inspect(f, func(n ast.Node) bool {
		lit, ok := n.(*ast.CompositeLit)
		if !ok || !isSelector(lit.Type, name, "Gap") {
			return true
		}

		for _, e := range lit.Elts {
			kv, ok := e.(*ast.KeyValueExpr)
			if key, isIdent := kv.Key.(*ast.Ident); !ok || !isIdent || key.Name != "Issues" {
				continue
			}

			out = append(out, issueIDs(s, kv.Value)...)
		}

		return true
	})

	return out
}

func issueIDs(s *source, v ast.Expr) []issueRef {
	list, ok := v.(*ast.CompositeLit)
	if !ok {
		return []issueRef{{pos: s.position(v)}}
	}

	out := make([]issueRef, 0, len(list.Elts))

	for _, e := range list.Elts {
		id, _ := stringLit(e)
		out = append(out, issueRef{pos: s.position(e), id: id})
	}

	return out
}

func isSelector(e ast.Expr, pkg, name string) bool {
	sel, ok := e.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != name {
		return false
	}

	x, ok := sel.X.(*ast.Ident)

	return ok && x.Name == pkg
}

// listenerAuthFile lists the listeners TestGuardEveryListenerEnforcesAuth
// expects to accept an unauthenticated write today: listener<TAB>issue<TAB>
// owner<TAB>symptom.
const listenerAuthFile = "cmd/cloudemu/testdata/listener_auth.txt"

// siteIssueRefs returns a finding for each line of a site<TAB>issue<TAB>
// owner<TAB>why file (the listener auth file, the catch-all file) whose issue
// is not open.
func siteIssueRefs(t *testing.T, root, file string, open func(string) bool) []string {
	t.Helper()

	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(file)))
	if err != nil {
		t.Fatal(err)
	}

	var bad []string

	for _, line := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
		fields := strings.Split(line, "\t")

		switch {
		case line == "" || strings.HasPrefix(line, "#"):
		case len(fields) != siteIssueFields:
			bad = append(bad, file+": "+line+": want site, issue, owner and why")
		case !open(fields[1]):
			bad = append(bad, file+": "+fields[0]+" names "+fields[1]+", which is not an open issue")
		}
	}

	return bad
}

const siteIssueFields = 4

// TestGapIssueRefFixtures: a Gap naming an open issue or a listed Deferrals
// row passes; one naming a fixed issue, an unlisted row or no literal fails.
func TestGapIssueRefFixtures(t *testing.T) {
	open := gapIDOpen(func(id string) bool { return id == "B1" }, []servetest.Deferral{{ID: "def-listed"}, {ID: "B1-def-listed"}})

	checkFixtures(t, "issue_ids", func(fset *token.FileSet, _ string, f *ast.File) []site {
		var out []site
		for _, ref := range badGapRefs(&source{fset: fset}, f, open) {
			out = append(out, site{key: ref.id, pos: ref.pos})
		}

		return out
	})
}

// TestRatchetIssueRefRejectsDeferral: a ratchet line names an issue, never a
// Deferrals row, also when the row is in the table.
func TestRatchetIssueRefRejectsDeferral(t *testing.T) {
	const listed = "B1-def-listed"

	open := func(id string) bool { return id == "B1" }
	if !gapIDOpen(open, []servetest.Deferral{{ID: listed}})(listed) {
		t.Fatalf("a Gap may name %s", listed)
	}

	lines := make([]ratchetLine, 0, 4)

	for _, raw := range []string{
		"server/x.go:F\tdebt\tB1\tWS1-1 removes it",
		"server/y.go:F\tdebt\t" + listed + "\tWS1-1 removes it",
		"server/z.go:F\tlock\t" + listed + "\tWS1-1 removes it",
		"server/w.go:F\tallow\t-\tpart of the harness",
	} {
		l, err := parseRatchetLine(raw)
		if err != nil {
			t.Fatal(err)
		}

		lines = append(lines, l)
	}

	bad := ratchetIssueRefs("x.txt", lines, open)
	if len(bad) != 2 || !strings.Contains(bad[0], "server/y.go") || !strings.Contains(bad[1], "server/z.go") {
		t.Errorf("findings = %v, want the two lines that name %s", bad, listed)
	}
}
