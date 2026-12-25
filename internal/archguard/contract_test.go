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

var guardName = regexp.MustCompile(`^TestGuard[A-Z]`)

// TestGuardDocsNameEveryGuard keeps the "Rules and guards" table of
// docs/architecture.md equal to the guards in the code: every TestGuard<Name>
// of the root module and contrib/terraform has one row naming its file, every
// row has a guard, and the rows are sorted. AGENTS.md must link the document,
// and every allow line of a ratchet file must give its reason.
func TestGuardDocsNameEveryGuard(t *testing.T) {
	rows, err := servetest.ArchitectureTable("Rules and guards", "Guard", "Rule", "File", "Added by")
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
			t.Errorf("%s (%s) has no row in the guard table of %s", name, file, servetest.ArchitectureDoc)
		case docFile != file:
			t.Errorf("guard table says %s lives in %s; it is in %s", name, docFile, file)
		}
	}

	for name := range inDocs {
		if _, ok := inCode[name]; !ok {
			t.Errorf("guard table lists %s, but no test has that name", name)
		}
	}

	agents, err := os.ReadFile(filepath.Join(repo(t).root, "AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(string(agents), "]("+servetest.ArchitectureDoc) {
		t.Errorf("AGENTS.md must link %s", servetest.ArchitectureDoc)
	}

	for _, file := range ratchetFiles(t) {
		if _, err := readRatchet(file); err != nil {
			t.Error(err)
		}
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
