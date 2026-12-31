package archguard

import (
	"go/ast"
	"go/token"
	"path"
	"strings"
	"testing"
)

const (
	cerrorsImport = "github.com/stackshy/cloudemu/v2/errors"
	wireImport    = "github.com/stackshy/cloudemu/v2/server/wire"
)

// TestGuardOneErrorMapperPerCodec keeps error mapping in the codecs of
// server/wire: no map literal keyed by a cerrors code, no switch with a
// cerrors code case, and no chain of cerrors.Is or cerrors.Is<Code> checks (a
// tagless switch, an if-else chain or separate ifs of one function that test
// the same error for two or more codes and choose a status) anywhere else in
// server/**. A service's errors.go may hold the Codes of a wire.Table: the
// overrides its codec resolves.
func TestGuardOneErrorMapperPerCodec(t *testing.T) {
	s := repo(t)
	files := prodFiles(s.files, []string{"server/"}, "server/wire/")

	checkRatchet(t, "error_mapper", s.ruleSites(t, files, cerrorsImport, errorMapperSites))
}

func TestOneErrorMapperFixtures(t *testing.T) { checkFixtures(t, "error_mapper", errorMapperSites) }

func errorMapperSites(fset *token.FileSet, rel string, f *ast.File) []site {
	pkg := importName(f, cerrorsImport)
	chained := map[*ast.IfStmt]bool{}
	overrides := tableOverrides(rel, f)
	httpName := importName(f, "net/http")

	return declSites(fset, rel, f, func(n ast.Node, _ ast.Decl) bool {
		switch n := n.(type) {
		case *ast.BlockStmt:
			return splitMapper(n, pkg, httpName)
		case *ast.CompositeLit:
			return !overrides[n] && codeKeyedMap(n, pkg)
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

// tableOverrides are the Codes maps of the wire.Table literals of an errors.go.
func tableOverrides(rel string, f *ast.File) map[*ast.CompositeLit]bool {
	out := map[*ast.CompositeLit]bool{}
	if path.Base(rel) != "errors.go" {
		return out
	}

	wire := importName(f, wireImport)

	ast.Inspect(f, func(n ast.Node) bool {
		if lit, ok := n.(*ast.CompositeLit); ok && isWireTable(lit, wire) {
			for _, e := range lit.Elts {
				if codes := codesField(e); codes != nil {
					out[codes] = true
				}
			}
		}

		return true
	})

	return out
}

func isWireTable(lit *ast.CompositeLit, wire string) bool {
	generic, ok := lit.Type.(*ast.IndexExpr)
	if !ok {
		return false
	}

	name, ok := isPkgSel(generic.X, wire)

	return ok && name == "Table"
}

// codesField is the map literal of a "Codes: map[...]..." element, else nil.
func codesField(e ast.Expr) *ast.CompositeLit {
	kv, ok := e.(*ast.KeyValueExpr)
	if !ok {
		return nil
	}

	if key, ok := kv.Key.(*ast.Ident); !ok || key.Name != "Codes" {
		return nil
	}

	codes, _ := kv.Value.(*ast.CompositeLit)

	return codes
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

// splitMapper reports a block with two or more separate ifs that test the same
// error with different cerrors.Is checks and use an http.Status in their body.
func splitMapper(b *ast.BlockStmt, pkg, httpName string) bool {
	codes := map[string]map[string]bool{} // the tested error -> the Is names
	ifs := map[string]map[ast.Stmt]bool{} // the tested error -> the ifs that test it

	for _, st := range b.List {
		is, ok := st.(*ast.IfStmt)
		if !ok || !usesStatus(is.Body, httpName) {
			continue
		}

		ast.Inspect(is.Cond, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}

			if name, ok := isPkgSel(call.Fun, pkg); ok && strings.HasPrefix(name, "Is") {
				base, names := selectorChain(call.Args[0])
				key := strings.Join(append([]string{base}, names...), ".")

				if codes[key] == nil {
					codes[key], ifs[key] = map[string]bool{}, map[ast.Stmt]bool{}
				}

				if name == "Is" && len(call.Args) == 2 {
					name, _ = isPkgSel(call.Args[1], pkg)
				}

				codes[key][name], ifs[key][st] = true, true
			}

			return true
		})
	}

	for key, names := range codes {
		if len(names) >= 2 && len(ifs[key]) >= 2 {
			return true
		}
	}

	return false
}

func usesStatus(n ast.Node, httpName string) bool {
	found := false

	ast.Inspect(n, func(m ast.Node) bool {
		if e, ok := m.(ast.Expr); ok {
			if name, ok := isPkgSel(e, httpName); ok && strings.HasPrefix(name, "Status") {
				found = true
			}
		}

		return !found
	})

	return found
}
