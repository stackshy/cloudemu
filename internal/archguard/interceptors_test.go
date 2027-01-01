package archguard

import (
	"go/ast"
	"go/token"
	"strconv"
	"testing"
)

// TestGuardInterceptorsOncePerDriver keeps the latency of a driver call in one
// place: outside features/, no declaration reads a Latency setting and waits
// on it (time.Sleep, time.After, time.NewTimer, time.AfterFunc, time.Tick,
// time.NewTicker). Ratchet
// testdata/interceptors.txt, keyed path:Func. TestGuardFeaturesOnlyThroughChain
// does the same for the other interceptors.
func TestGuardInterceptorsOncePerDriver(t *testing.T) {
	s := repo(t)
	files := prodFiles(s.files, []string{""}, append(testSupport(), "features/")...)

	checkRatchet(t, "interceptors", s.ruleSites(t, files, "", interceptorSites))
}

func TestInterceptorsOncePerDriverFixtures(t *testing.T) {
	checkFixtures(t, "interceptors", interceptorSites)
}

// interceptorSites returns each declaration that reads a Latency setting and
// waits on it.
func interceptorSites(fset *token.FileSet, rel string, f *ast.File) []site {
	timeName := importName(f, "time")
	if timeName == "" {
		return nil
	}

	var out []site

	for _, d := range f.Decls {
		var (
			readsLatency bool
			waits        []ast.Node
		)

		ast.Inspect(d, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.SelectorExpr:
				if n.Sel.Name == "Latency" {
					readsLatency = true
				}
			case *ast.CallExpr:
				if name, ok := isPkgSel(n.Fun, timeName); ok && isWait(name) {
					waits = append(waits, n)
				}
			}

			return true
		})

		if !readsLatency {
			continue
		}

		for _, w := range waits {
			at := fset.Position(w.Pos())
			out = append(out, site{key: declKey(rel, d), pos: at.Filename + ":" + strconv.Itoa(at.Line)})
		}
	}

	return out
}

// isWait reports whether time.<name> waits for a duration.
func isWait(name string) bool {
	switch name {
	case "Sleep", "After", "NewTimer", "AfterFunc", "Tick", "NewTicker":
		return true
	}

	return false
}
