package archguard

import (
	"go/ast"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestGuardKnownIssueIDs keeps every reference to an architecture issue
// pointing at an open row of docs/architecture.md: the ids in each
// servetest.Gap literal, each debt or lock ratchet line, each line of the
// listener auth guard's known failures and each known catch-all. It also checks that every Deferrals
// row names an issue that exists. A closer that sets its row fixed while a
// Gap or line still names the id fails here.
func TestGuardKnownIssueIDs(t *testing.T) {
	issues, err := servetest.Issues()
	if err != nil {
		t.Fatal(err)
	}

	open := func(id string) bool { return issues[id].Status == servetest.StatusOpen }

	s := repo(t)

	var bad []string

	// The harness self-tests run against their own fixture table.
	for _, f := range s.filesWith(t, goFiles(s.files, "internal/servetest/"), "Gap{") {
		for _, ref := range gapIssueRefs(s, f) {
			if ref.id == "" {
				bad = append(bad, ref.pos+": Gap.Issues must be a list of string literals")
			} else if !open(ref.id) {
				bad = append(bad, ref.pos+": Gap names "+ref.id+", which is not an open issue")
			}
		}
	}

	for _, file := range ratchetFiles(t) {
		lines, err := readRatchet(file)
		if err != nil {
			bad = append(bad, err.Error())

			continue
		}

		for _, l := range lines {
			if (l.Class == classDebt || l.Class == classLock) && !open(l.Issue) {
				bad = append(bad, file+": "+l.Path+" names "+l.Issue+", which is not an open issue")
			}
		}
	}

	bad = append(bad, siteIssueRefs(t, s.root, listenerAuthFile, open)...)
	bad = append(bad, siteIssueRefs(t, s.root, servetest.CatchAllFile, open)...)

	deferrals, err := servetest.Deferrals()
	if err != nil {
		t.Fatal(err)
	}

	for _, d := range deferrals {
		if _, ok := issues[d.Issue]; d.Issue != "-" && !ok {
			bad = append(bad, "Deferrals row "+d.ID+" names "+d.Issue+", which is not in the issue table")
		}
	}

	slices.Sort(bad)

	if len(bad) > 0 {
		t.Errorf("issue references that do not match docs/architecture.md:\n%s", strings.Join(bad, "\n"))
	}
}

type issueRef struct{ pos, id string }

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
