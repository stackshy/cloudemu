package archguard

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// launcherExcluded are the places that may start serve by hand: the harness
// itself, the shipped testcontainers module (its own container command) and
// the engines server (another binary).
var launcherExcluded = []string{"internal/servetest/", "contrib/testcontainers/", "contrib/server/"}

// TestGuardOneServeLauncher keeps every test that runs cloudemu serve on
// internal/servetest, so ports, TLS, environment, log scan and cleanup are
// the same everywhere. It flags a "serve" literal that is the first element
// of a []string literal, or the first argument after the binary in
// exec.Command or exec.CommandContext, in a test file of the root module or
// contrib/terraform.
func TestGuardOneServeLauncher(t *testing.T) {
	s := repo(t)

	var found []string

	for _, f := range s.filesWith(t, testFiles(s.files, launcherExcluded...), `"serve"`) {
		found = append(found, serveLaunches(s.fset, f)...)
	}

	slices.Sort(found)

	if len(found) > 0 {
		t.Errorf("start serve with servetest.Start, not by hand:\n%s", strings.Join(found, "\n"))
	}
}

// TestOneServeLauncherFixtures proves the scanner catches each shape: every
// line marked "// want" in testdata/src/launcher must be flagged, and nothing
// else.
func TestOneServeLauncherFixtures(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join("testdata", "src", "launcher", "*.go"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no launcher fixtures: %v", err)
	}

	fset := token.NewFileSet()

	var want, got []string

	for _, p := range paths {
		src, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}

		f, err := parser.ParseFile(fset, p, src, parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}

		for i, line := range strings.Split(string(src), "\n") {
			if strings.HasSuffix(strings.TrimSpace(line), "// want") {
				want = append(want, p+":"+strconv.Itoa(i+1))
			}
		}

		got = append(got, serveLaunches(fset, f)...)
	}

	slices.Sort(want)
	slices.Sort(got)

	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("flagged:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// serveLaunches returns path:line of every hand-made serve launch in f.
func serveLaunches(fset *token.FileSet, f *ast.File) []string {
	execName := importName(f, "os/exec")

	var out []string

	ast.Inspect(f, func(n ast.Node) bool {
		var arg ast.Expr

		switch n := n.(type) {
		case *ast.CompositeLit:
			if isStringSlice(n.Type) && len(n.Elts) > 0 {
				arg = n.Elts[0]
			}
		case *ast.CallExpr:
			arg = execServeArg(n, execName)
		}

		if v, ok := stringLit(arg); ok && v == "serve" {
			p := fset.Position(arg.Pos())
			out = append(out, p.Filename+":"+strconv.Itoa(p.Line))
		}

		return true
	})

	return out
}

func isStringSlice(e ast.Expr) bool {
	at, ok := e.(*ast.ArrayType)
	if !ok || at.Len != nil {
		return false
	}

	id, ok := at.Elt.(*ast.Ident)

	return ok && id.Name == "string"
}

// execServeArg returns the argument after the binary of an exec.Command or
// exec.CommandContext call.
func execServeArg(call *ast.CallExpr, execName string) ast.Expr {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || execName == "" {
		return nil
	}

	if x, ok := sel.X.(*ast.Ident); !ok || x.Name != execName {
		return nil
	}

	idx := map[string]int{"Command": 1, "CommandContext": 2}[sel.Sel.Name]
	if idx == 0 || len(call.Args) <= idx {
		return nil
	}

	return call.Args[idx]
}
