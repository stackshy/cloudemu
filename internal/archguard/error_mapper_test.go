package archguard

import (
	"go/ast"
	"go/token"
	"strings"
	"testing"
)

const cerrorsImport = "github.com/stackshy/cloudemu/v2/errors"

// TestGuardOneErrorMapperPerCodec keeps error mapping in the codecs of
// server/wire: no map literal keyed by a cerrors code, no switch with a
// cerrors code case, and no chain of cerrors.Is or cerrors.Is<Code> checks (a
// tagless switch or an if-else chain with two or more) anywhere else in
// server/**.
func TestGuardOneErrorMapperPerCodec(t *testing.T) {
	s := repo(t)
	files := prodFiles(s.files, []string{"server/"}, "server/wire/")

	checkRatchet(t, "error_mapper", s.ruleSites(t, files, cerrorsImport, errorMapperSites))
}

func TestOneErrorMapperFixtures(t *testing.T) { checkFixtures(t, "error_mapper", errorMapperSites) }

func errorMapperSites(fset *token.FileSet, rel string, f *ast.File) []site {
	pkg := importName(f, cerrorsImport)
	chained := map[*ast.IfStmt]bool{}

	return declSites(fset, rel, f, func(n ast.Node, _ ast.Decl) bool {
		switch n := n.(type) {
		case *ast.CompositeLit:
			return codeKeyedMap(n, pkg)
		case *ast.SwitchStmt:
			return codeSwitch(n, pkg)
		case *ast.IfStmt:
			if chained[n] || !containsIs(n.Cond, pkg) {
				return false
			}

			next, ok := n.Else.(*ast.IfStmt)
			if !ok || !containsIs(next.Cond, pkg) {
				return false
			}

			for ok {
				chained[next] = true
				next, ok = next.Else.(*ast.IfStmt)
			}

			return true
		}

		return false
	})
}

func codeKeyedMap(lit *ast.CompositeLit, pkg string) bool {
	mt, ok := lit.Type.(*ast.MapType)
	if !ok {
		return false
	}

	if _, ok := isPkgSel(mt.Key, pkg); ok {
		return true
	}

	for _, e := range lit.Elts {
		if kv, ok := e.(*ast.KeyValueExpr); ok {
			if _, ok := isPkgSel(kv.Key, pkg); ok {
				return true
			}
		}
	}

	return false
}

// codeSwitch is a switch with a cerrors code case, or a tagless switch with
// two or more cerrors.Is cases.
func codeSwitch(sw *ast.SwitchStmt, pkg string) bool {
	isCases := 0

	for _, stmt := range sw.Body.List {
		cc, ok := stmt.(*ast.CaseClause)
		if !ok {
			continue
		}

		for _, e := range cc.List {
			if _, ok := isPkgSel(e, pkg); ok {
				return true
			}

			if sw.Tag == nil && containsIs(e, pkg) {
				isCases++
			}
		}
	}

	return isCases >= 2
}

func containsIs(e ast.Expr, pkg string) bool {
	found := false

	ast.Inspect(e, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			if name, ok := isPkgSel(call.Fun, pkg); ok && strings.HasPrefix(name, "Is") {
				found = true
			}
		}

		return !found
	})

	return found
}
