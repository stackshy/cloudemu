package archguard

import (
	"go/ast"
	"go/token"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// interceptorFeatures are the packages of the interceptor features under
// features/: recording, metrics, rate limit, fault injection and chaos.
func interceptorFeatures() []string {
	return []string{"chaos", "inject", "metrics", "ratelimit", "recorder"}
}

// TestGuardInterceptorsOncePerDriver keeps the interceptors in one place per
// driver: the portable wrapper in services/<svc> (contract 1: applied once
// per driver, never a second copy per service or per path). Outside
// features/ and those wrappers, no non-test file imports
// features/{chaos,inject,metrics,ratelimit,recorder}, so no handler, gate,
// provider or server process holds an injector, recorder, limiter or
// collector or runs its own fault check; and no declaration reads a Latency
// setting and waits on it (time.Sleep, time.After, time.NewTimer,
// time.AfterFunc, time.Tick, time.NewTicker). Ratchet
// testdata/interceptors.txt, keyed "path:import <pkg>" for an import and
// path:Func for a latency wait.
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
// services/<svc>/x.go, where the interceptors are applied today.
func portableWrapper(rel string) bool {
	parts := strings.Split(rel, "/")

	return len(parts) == 3 && parts[0] == "services"
}

// interceptorSites returns each import of an interceptor feature package and
// each declaration that reads a Latency setting and waits on it.
func interceptorSites(fset *token.FileSet, rel string, f *ast.File) []site {
	var out []site

	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}

		feature, ok := strings.CutPrefix(p, modulePath+"/features/")
		if top, _, _ := strings.Cut(feature, "/"); !ok || !slices.Contains(interceptorFeatures(), top) {
			continue
		}

		at := fset.Position(imp.Pos())
		out = append(out, site{key: rel + ":import features/" + feature, pos: at.Filename + ":" + strconv.Itoa(at.Line)})
	}

	timeName := importName(f, "time")
	if timeName == "" {
		return out
	}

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
