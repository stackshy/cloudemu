package archguard

import (
	"go/ast"
	"go/token"
	"testing"
)

// requestContextExcluded are the server packages that own a context of their
// own: the process, and the shared wire code that makes the shutdown context.
func requestContextExcluded() []string {
	return append([]string{"server/serverkit/", "server/wire/"}, testSupport()...)
}

// TestGuardHandlersUseTheRequestContext keeps every driver call of a request
// on its context: context.Background and context.TODO in server/** lose the
// request mark, so one request would take more than one token of a rate limit,
// and its project, account and region.
func TestGuardHandlersUseTheRequestContext(t *testing.T) {
	s := repo(t)
	files := prodFiles(s.files, []string{"server/"}, requestContextExcluded()...)

	for _, site := range s.ruleSites(t, files, `"context"`, requestContextSites) {
		t.Errorf("%s: pass the context of the request, not a new one (%s)", site.pos, site.key)
	}
}

func TestRequestContextFixtures(t *testing.T) {
	checkFixtures(t, "request_context", requestContextSites)
}

func requestContextSites(fset *token.FileSet, rel string, f *ast.File) []site {
	contextName := importName(f, "context")

	return declSites(fset, rel, f, func(n ast.Node, _ ast.Decl) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return false
		}

		name, ok := isPkgSel(sel, contextName)

		return ok && (name == "Background" || name == "TODO")
	})
}
