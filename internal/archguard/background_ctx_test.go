package archguard

import (
	"go/ast"
	"go/token"
	"slices"
	"testing"
)

// rootContexts are the functions that make a context of their own: newRunGroup
// for work its owner cancels on reset and shutdown, SetDefaultNetworks for the
// wiring of a new cloud, the others because the driver method that calls them
// takes none. No caller of those holds a lock.
func rootContexts() []string {
	return []string{
		"providers/aws/sfn/background.go:newRunGroup",
		"providers/azure/cosmosdb/container.go:Mock.childDeleted",
		"providers/gcp/resourcemanager/resourcemanager.go:Mock.SetDefaultNetworks",
		"providers/azure/monitor/activitylog.go:Mock.publishResourceEvent",
	}
}

// TestGuardNoBackgroundContextInProviders finds context.Background() and
// context.TODO() in provider code. Such a context has no lifecycle.Boundary, so
// an effect deferred on it runs at once, under the lock, and it drops the
// caller's delivery depth and write scope. Work that must survive the caller
// uses context.WithoutCancel.
func TestGuardNoBackgroundContextInProviders(t *testing.T) {
	s := repo(t)

	left := rootContexts()

	for _, x := range s.ruleSites(t, prodFiles(s.files, []string{"providers/"}), "", backgroundCtxSites) {
		if i := slices.Index(left, x.key); i >= 0 {
			left = slices.Delete(left, i, i+1)

			continue
		}

		t.Errorf("%s: %s makes a context of its own; pass the caller's ctx, or context.WithoutCancel(ctx) for work that outlives it",
			x.pos, x.key)
	}

	for _, key := range left {
		t.Errorf("rootContexts names %s, which makes no context: drop it", key)
	}
}

func TestBackgroundContextFixtures(t *testing.T) {
	checkFixtures(t, "background_ctx", backgroundCtxSites)
}

func backgroundCtxSites(fset *token.FileSet, rel string, f *ast.File) []site {
	ctxName := importName(f, "context")

	return declSites(fset, rel, f, func(n ast.Node, _ ast.Decl) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return false
		}

		name, ok := isPkgSel(call.Fun, ctxName)

		return ok && (name == "Background" || name == "TODO")
	})
}
