package archguard

import (
	"go/ast"
	"go/token"
	"strconv"
	"strings"
	"testing"
)

// TestGuardInterceptorsOncePerDriver keeps the latency of a driver call in one
// place: outside features/ and the portable wrappers in services/<svc>, no
// declaration reads a Latency setting and waits on it (time.Sleep, time.After,
// time.NewTimer, time.AfterFunc, time.Tick, time.NewTicker). Ratchet
// testdata/interceptors.txt, keyed path:Func. TestGuardFeaturesOnlyThroughChain
// does the same for the other interceptors.
func TestGuardInterceptorsOncePerDriver(t *testing.T) {
	s := repo(t)

	var files []string

	for _, rel := range goFiles(s.files, append(testSupport(), "features/")...) {
		if !strings.HasSuffix(rel, "_test.go") && !portableWrapper(rel) {
			files = append(files, rel)
		}
	}

	checkRatchet(t, "interceptors", s.ruleSites(t, files, "", interceptorSites))
}

func TestInterceptorsOncePerDriverFixtures(t *testing.T) {
	checkFixtures(t, "interceptors", interceptorSites)
}

// portableWrapper reports whether rel is a file of a portable API package,
// services/<svc>/x.go. WS4-06d deletes them.
func portableWrapper(rel string) bool {
	parts := strings.Split(rel, "/")

	return len(parts) == 3 && parts[0] == "services"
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
