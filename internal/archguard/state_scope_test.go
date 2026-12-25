package archguard

import (
	"go/ast"
	"go/token"
	"testing"
)

// TestGuardNoDetachedScope keeps write scopes tied to the work that runs in
// them: outside tests no EnterContext takes context.Background() or
// context.TODO(). A scope on a fresh context loses the caller's scope, so the
// work it does is counted twice or never parks with its caller.
func TestGuardNoDetachedScope(t *testing.T) {
	s := repo(t)

	for _, st := range s.ruleSites(t, prodFiles(s.files, []string{""}), "EnterContext(", detachedScopeSites) {
		t.Errorf("%s: %s enters a write scope on a detached context", st.pos, st.key)
	}
}

func TestNoDetachedScopeFixtures(t *testing.T) {
	checkFixtures(t, "detachedscope", detachedScopeSites)
}

// detachedScopeSites returns a site, keyed path:Func, per EnterContext call
// whose first argument is context.Background() or context.TODO().
func detachedScopeSites(fset *token.FileSet, rel string, f *ast.File) []site {
	ctxPkg := importName(f, "context")

	return declSites(fset, rel, f, func(n ast.Node, _ ast.Decl) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) == 0 {
			return false
		}

		if sel, ok := call.Fun.(*ast.SelectorExpr); !ok || sel.Sel.Name != "EnterContext" {
			return false
		}

		arg, ok := call.Args[0].(*ast.CallExpr)
		if !ok {
			return false
		}

		name, ok := isPkgSel(arg.Fun, ctxPkg)

		return ok && (name == "Background" || name == "TODO")
	})
}
