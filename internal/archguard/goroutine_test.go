package archguard

import (
	"go/ast"
	"go/token"
	"testing"
)

// goroutineScope is every layer whose background work must stop on reset and
// shutdown.
func goroutineScope() []string {
	return []string{"server/", "providers/", "services/", "features/", "internal/"}
}

// goroutineOwners are the places that may start one: internal/lifecycle,
// whose Group and Pool cancel their goroutines and wait for them, and the gRPC
// transport.
func goroutineOwners() []string {
	return []string{"internal/lifecycle/", "server/grpc/grpc.go"}
}

// TestGuardGoroutines finds every place outside goroutineOwners that starts
// background work: a go statement, time.AfterFunc, or a .Go call
// (sync.WaitGroup.Go, errgroup.Group.Go). The test support is outside the
// rule.
func TestGuardGoroutines(t *testing.T) {
	s := repo(t)
	files := prodFiles(s.files, goroutineScope(), append(goroutineOwners(), testSupport()...)...)

	checkRatchet(t, "goroutine", s.ruleSites(t, files, "", goroutineSites))
}

func TestGoroutineFixtures(t *testing.T) { checkFixtures(t, "goroutine", goroutineSites) }

func goroutineSites(fset *token.FileSet, rel string, f *ast.File) []site {
	timeName := importName(f, "time")

	return declSites(fset, rel, f, func(n ast.Node, _ ast.Decl) bool {
		switch n := n.(type) {
		case *ast.GoStmt:
			return true
		case *ast.CallExpr:
			if name, ok := isPkgSel(n.Fun, timeName); ok {
				return name == "AfterFunc"
			}

			sel, ok := n.Fun.(*ast.SelectorExpr)

			return ok && sel.Sel.Name == "Go"
		}

		return false
	})
}
