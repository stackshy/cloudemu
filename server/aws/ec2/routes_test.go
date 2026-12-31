package ec2

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"testing"
)

// TestClaimsActionCoversDispatch checks that claimsAction knows every action
// the "switch action" statements of this package dispatch on, and no other
// service's action.
func TestClaimsActionCoversDispatch(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}

	served := 0

	for _, name := range files {
		if ok, _ := filepath.Match("*_test.go", name); ok {
			continue
		}

		f, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}

		ast.Inspect(f, func(n ast.Node) bool {
			sw, ok := n.(*ast.SwitchStmt)
			if !ok {
				return true
			}

			if tag, ok := sw.Tag.(*ast.Ident); !ok || tag.Name != "action" {
				return true
			}

			for _, action := range caseStrings(t, sw) {
				served++

				if !claimsAction(action) {
					t.Errorf("%s dispatches %s, which claimsAction does not list", name, action)
				}
			}

			return true
		})
	}

	if served < 290 {
		t.Errorf("found only %d dispatched actions; the switch statements changed shape", served)
	}

	for _, other := range []string{"CreateQueue", "CreateTopic", "FrobnicateThings", ""} {
		if claimsAction(other) {
			t.Errorf("claimsAction(%q) = true", other)
		}
	}
}

// caseStrings are the string literals in the cases of sw.
func caseStrings(t *testing.T, sw *ast.SwitchStmt) []string {
	t.Helper()

	var out []string

	for _, stmt := range sw.Body.List {
		for _, e := range stmt.(*ast.CaseClause).List {
			lit, ok := e.(*ast.BasicLit)
			if !ok {
				t.Errorf("a case of switch action is not a string literal: %T", e)
				continue
			}

			s, err := strconv.Unquote(lit.Value)
			if err != nil {
				t.Fatal(err)
			}

			out = append(out, s)
		}
	}

	return out
}
