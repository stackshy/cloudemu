package archguard

import (
	"go/ast"
	"go/token"
	"testing"
)

// outboundScope is every layer that could send a request out of the process.
func outboundScope() []string {
	return []string{"providers/", "services/", "server/", "features/", "internal/"}
}

// TestGuardOutboundOnlyThroughOutbound keeps every request that leaves the
// process on one client (internal/outbound): no http.Client{} or
// http.Transport{} literal, http.DefaultClient, http.DefaultTransport,
// http.Get or http.Post anywhere else. Allow lines are only for clients that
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
			name, ok := isPkgSel(n.Type, httpName)

			return ok && (name == "Client" || name == "Transport")
		case *ast.SelectorExpr:
			name, ok := isPkgSel(n, httpName)

			return ok && (name == "DefaultClient" || name == "DefaultTransport" || name == "Get" || name == "Post")
		}

		return false
	})
}
