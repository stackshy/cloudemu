package archguard

import (
	"go/ast"
	"go/token"
	"strings"
	"testing"
)

const configImport = "github.com/stackshy/cloudemu/v2/config"

// clockScope is where time comes only from config.Clock.
func clockScope() []string {
	return []string{"server/", "providers/", "services/", "features/", "internal/"}
}

// clockExcluded are the process-level server packages and the test support.
func clockExcluded() []string {
	return append([]string{"server/serverkit/", "server/serveflags/", "server/admin/"}, testSupport()...)
}

// TestGuardClock keeps time on config.Clock, so FakeClock and time travel
// reach every rule. It flags time.Now (also as a function value), time.Since,
// time.Until and config.RealClock{} in the Server, provider, service, feature
// and internal layers, a RealClock{} in config other than the default, and a
// config.NewOptions call, whose clock is the real one unless an option sets it:
// allowed are a call that hands on the caller's options, as the provider
// factories do, and in server/** a func named assemble.
func TestGuardClock(t *testing.T) {
	s := repo(t)

	sites := s.ruleSites(t, prodFiles(s.files, clockScope(), clockExcluded()...), "", clockSites)
	sites = append(sites, s.ruleSites(t, prodFiles(s.files, []string{"config/"}), "RealClock{", clockSites)...)

	checkRatchet(t, "clock", sites)
}

func TestClockFixtures(t *testing.T) { checkFixtures(t, "clock", clockSites) }

func clockSites(fset *token.FileSet, rel string, f *ast.File) []site {
	timeName := importName(f, "time")
	configName := importName(f, configImport)
	inServer := strings.HasPrefix(rel, "server/")
	inConfig := f.Name.Name == "config" && strings.HasPrefix(rel, "config/")

	return declSites(fset, rel, f, func(n ast.Node, d ast.Decl) bool {
		switch n := n.(type) {
		case *ast.SelectorExpr:
			name, ok := isPkgSel(n, timeName)

			return ok && !inConfig && (name == "Now" || name == "Since" || name == "Until")
		case *ast.CompositeLit:
			if name, ok := isPkgSel(n.Type, configName); ok {
				return name == "RealClock"
			}

			id, ok := n.Type.(*ast.Ident)

			return ok && inConfig && id.Name == "RealClock"
		case *ast.CallExpr:
			name, ok := isPkgSel(n.Fun, configName)

			return ok && name == "NewOptions" && !n.Ellipsis.IsValid() && !(inServer && isAssemble(d))
		}

		return false
	})
}

func isAssemble(d ast.Decl) bool {
	fn, ok := d.(*ast.FuncDecl)

	return ok && fn.Name.Name == "assemble"
}
