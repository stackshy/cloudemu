package archguard

import (
	"go/ast"
	"go/token"
	"slices"
	"testing"
)

// outboundScope is every layer that could send a request out of the process.
func outboundScope() []string {
	return []string{"providers/", "services/", "server/", "features/", "internal/"}
}

// TestGuardOutboundOnlyThroughOutbound keeps every request that leaves the
// process on one client (internal/outbound): no http.Client or http.Transport
// value (a literal, new or a declared variable), http.DefaultClient,
// http.DefaultTransport, http.Get, http.Head, http.Post or http.PostForm
// anywhere else. Allow lines are only for clients that
// never leave the process.
func TestGuardOutboundOnlyThroughOutbound(t *testing.T) {
	s := repo(t)
	files := prodFiles(s.files, outboundScope(), append([]string{"internal/outbound/"}, testSupport()...)...)

	checkRatchet(t, "outbound", s.ruleSites(t, files, `"net/http"`, outboundSites))
}

func TestOutboundFixtures(t *testing.T) { checkFixtures(t, "outbound", outboundSites) }

func outboundSites(fset *token.FileSet, rel string, f *ast.File) []site {
	httpName := importName(f, "net/http")

	return declSites(fset, rel, f, func(n ast.Node, _ ast.Decl) bool {
		switch n := n.(type) {
		case *ast.CompositeLit:
			return isClientType(n.Type, httpName)
		case *ast.ValueSpec:
			return isClientType(n.Type, httpName)
		case *ast.CallExpr:
			fn, ok := n.Fun.(*ast.Ident)

			return ok && fn.Name == "new" && len(n.Args) == 1 && isClientType(n.Args[0], httpName)
		case *ast.SelectorExpr:
			name, ok := isPkgSel(n, httpName)

			return ok && slices.Contains(clientUses(), name)
		}

		return false
	})
}

// clientUses are the names of net/http that send a request with its default
// client, or that client itself.
func clientUses() []string {
	return []string{"DefaultClient", "DefaultTransport", "Get", "Head", "Post", "PostForm"}
}

func isClientType(e ast.Expr, httpName string) bool {
	name, ok := isPkgSel(e, httpName)

	return ok && (name == "Client" || name == "Transport")
}
