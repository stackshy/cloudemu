package archguard

import (
	"go/ast"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

var (
	guardName    = regexp.MustCompile(`^TestGuard[A-Z]`)
	guardMention = regexp.MustCompile(`TestGuard[A-Za-z0-9]+`)
)

// rulesSection is the heading of the list of rules, each with the guards that
// enforce it.
const rulesSection = "## The rules"

// architectureDoc explains the architecture. It leads a reader to
// servetest.RulesDoc.
const architectureDoc = "docs/architecture.md"

// TestGuardDocsNameEveryGuard keeps the "Rules and guards" table of
// docs/architecture-rules.md equal to the guards in the code: every
// TestGuard<Name> of the root module and contrib/terraform has one row naming
// its file, every row has a guard, and the rows are sorted. Every guard the
// list of rules names exists. AGENTS.md must link docs/architecture.md, which
// must link the rules, and every allow line of a ratchet file must give its
// reason.
func TestGuardDocsNameEveryGuard(t *testing.T) {
	rows, err := servetest.RulesTable("Rules and guards", "Guard", "Rule", "File", "Added by")
	if err != nil {
		t.Fatal(err)
	}

	inDocs := map[string]string{}

	var names []string

	for _, r := range rows {
		name, file := strings.Trim(r[0], "`"), strings.Trim(r[2], "`")
		if _, dup := inDocs[name]; dup {
			t.Errorf("guard %s is listed twice", name)
		}

		inDocs[name] = file
		names = append(names, name)
	}

	if !slices.IsSorted(names) {
		t.Errorf("sort the guard rows by name: %v", names)
	}

	inCode := guardsInCode(t)

	for name, file := range inCode {
		switch docFile, ok := inDocs[name]; {
		case !ok:
			t.Errorf("%s (%s) has no row in the guard table of %s", name, file, servetest.RulesDoc)
		case docFile != file:
			t.Errorf("guard table says %s lives in %s; it is in %s", name, docFile, file)
		}
	}

	for name := range inDocs {
		if _, ok := inCode[name]; !ok {
			t.Errorf("guard table lists %s, but no test has that name", name)
		}
	}

	doc, err := os.ReadFile(filepath.Join(repo(t).root, servetest.RulesDoc))
	if err != nil {
		t.Fatal(err)
	}

	rules, ok := markdownSection(string(doc), rulesSection)
	if !ok {
		t.Fatalf("%s has no %q section", servetest.RulesDoc, rulesSection)
	}

	for _, name := range guardMention.FindAllString(rules, -1) {
		if _, ok := inCode[name]; !ok {
			t.Errorf("%s: %q names %s, but no test has that name: a rule is enforced only by a guard that exists",
				servetest.RulesDoc, rulesSection, name)
		}
	}

	for file, link := range map[string]string{"AGENTS.md": architectureDoc, architectureDoc: filepath.Base(servetest.RulesDoc)} {
		text, err := os.ReadFile(filepath.Join(repo(t).root, file))
		if err != nil {
			t.Fatal(err)
		}

		if !strings.Contains(string(text), "]("+link) {
			t.Errorf("%s must link %s", file, link)
		}
	}

	for _, file := range ratchetFiles(t) {
		if _, err := readRatchet(file); err != nil {
			t.Error(err)
		}
	}
}

// markdownSection returns the text under heading up to the next heading of
// the same or a higher level.
func markdownSection(doc, heading string) (string, bool) {
	_, rest, ok := strings.Cut(doc, "\n"+heading+"\n")
	if !ok {
		return "", false
	}

	depth := strings.Index(heading, " ")
	lines := strings.Split(rest, "\n")

	for i, line := range lines {
		hashes := len(line) - len(strings.TrimLeft(line, "#"))
		if hashes > 0 && hashes <= depth && strings.HasPrefix(line[hashes:], " ") {
			return strings.Join(lines[:i], "\n"), true
		}
	}

	return rest, true
}

func TestMarkdownSection(t *testing.T) {
	doc := "# T\n## A\nx TestGuardOne\n### Sub\ny TestGuardTwo\n## B\nz TestGuardThree\n"

	got, ok := markdownSection(doc, "## A")
	if !ok || !strings.Contains(got, "TestGuardTwo") || strings.Contains(got, "TestGuardThree") {
		t.Fatalf("section A = %q, %v: want the text and its subsections up to ## B", got, ok)
	}

	if _, ok := markdownSection(doc, "## C"); ok {
		t.Fatal("a missing heading was found")
	}
}

// guardsInCode maps every TestGuard<Name> function to its file.
func guardsInCode(t *testing.T) map[string]string {
	t.Helper()

	s := repo(t)
	out := map[string]string{}

	for rel, f := range s.filesWith(t, testFiles(s.files), "func TestGuard") {
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if ok && fn.Recv == nil && guardName.MatchString(fn.Name.Name) {
				out[fn.Name.Name] = rel
			}
		}
	}

	return out
}
