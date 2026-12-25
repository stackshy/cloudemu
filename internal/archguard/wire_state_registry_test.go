package archguard

import (
	"go/ast"
	"go/token"
	"strconv"
	"testing"
)

const handlerStateImport = modulePath + "/providers/azure/handlerstate"

// TestGuardWireStateRegistries finds the side doors that let a handler's own
// state into a provider snapshot: a persistHandlerState registration (keyed
// by its name), a declaration that takes a handlerstate.Persister, and
// calls to AttachWireState and RegisterAdminState. State belongs in the
// provider; each line is removed by the commit that moves it there.
func TestGuardWireStateRegistries(t *testing.T) {
	s := repo(t)
	files := prodFiles(s.files, []string{"server/", "providers/", "services/", "features/", "internal/"}, testSupport()...)

	var sites []site

	for _, needle := range []string{"persistHandlerState(", "handlerstate.Persister", ".AttachWireState(", ".RegisterAdminState("} {
		sites = append(sites, s.ruleSites(t, files, needle, wireStateSites)...)
	}

	checkRatchet(t, "wire_state_registry", sites)
}

func TestWireStateRegistriesFixtures(t *testing.T) {
	checkFixtures(t, "wirestate", wireStateSites)
}

func wireStateSites(fset *token.FileSet, rel string, f *ast.File) []site {
	hs := importName(f, handlerStateImport)

	var out []site

	for _, d := range f.Decls {
		fn, isFunc := d.(*ast.FuncDecl)
		if isFunc && fn.Recv == nil && hs != "" && takesPersister(fn, hs) {
			out = append(out, site{key: declKey(rel, d), pos: position(fset, fn)})
		}

		ast.Inspect(d, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}

			switch name := typeName(call.Fun); name {
			case "persistHandlerState":
				label := "?"
				if len(call.Args) > 1 {
					if v, ok := stringLit(call.Args[1]); ok {
						label = v
					}
				}

				out = append(out, site{key: declKey(rel, d) + ":" + label, pos: position(fset, call)})
			case "AttachWireState", "RegisterAdminState":
				if _, isSel := call.Fun.(*ast.SelectorExpr); isSel {
					out = append(out, site{key: declKey(rel, d) + ":" + name, pos: position(fset, call)})
				}
			}

			return true
		})
	}

	return out
}

// takesPersister reports whether a function has a handlerstate.Persister
// parameter.
func takesPersister(fn *ast.FuncDecl, pkg string) bool {
	for _, p := range fn.Type.Params.List {
		if name, ok := isPkgSel(p.Type, pkg); ok && name == "Persister" {
			return true
		}
	}

	return false
}

func position(fset *token.FileSet, n ast.Node) string {
	p := fset.Position(n.Pos())

	return p.Filename + ":" + strconv.Itoa(p.Line)
}
