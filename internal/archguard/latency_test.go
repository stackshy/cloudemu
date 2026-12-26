package archguard

import (
	"go/ast"
	"go/token"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const interceptPkg = "features/intercept"

// delayCallers are the files that may call intercept.Delay: the HTTP and gRPC
// listeners of serve, and the chain step of the library.
func delayCallers() []string {
	return []string{"features/intercept/intercept.go", "server/serverkit/grpc.go", "server/serverkit/middleware.go"}
}

// latencyReaders are the files that may read a Latency setting next to an
// import of config: the chain, which reads config.Options.Latency, and
// serveflags and serverkit, which read the --latency flag. chaos and admin read the latency
// of a chaos scenario.
func latencyReaders() []string {
	return append(delayCallers(), "config/", "features/chaos/", "server/admin/", "server/serveflags/", "server/serverkit/serverkit.go")
}

// TestGuardOneLatencyStep keeps one latency function: intercept.Delay is
// called only by the serve listeners and the chain step, and
// config.Options.Latency is read only by the chain, so a request is delayed
// once and no provider or handler delays it again. Strict, no ratchet.
func TestGuardOneLatencyStep(t *testing.T) {
	s := repo(t)
	files := prodFiles(s.files, []string{""}, testSupport()...)

	for _, st := range s.ruleSites(t, files, "", latencySites) {
		t.Errorf("%s: %s adds a second latency step. The delay is the chain's (config.WithLatency) or the listener's "+
			"(--latency)", st.pos, st.key)
	}

	for _, f := range delayCallers() {
		if !slices.Contains(files, f) {
			t.Errorf("%s is gone: update delayCallers", f)
		}
	}
}

func TestOneLatencyStepFixtures(t *testing.T) {
	checkFixtures(t, "latency", latencySites)
}

// latencySites returns each use of intercept.Delay outside delayCallers and
// each read of a Latency field outside latencyReaders in a file that imports
// config.
func latencySites(fset *token.FileSet, rel string, f *ast.File) []site {
	mayDelay := slices.Contains(delayCallers(), rel)
	mayRead := hasAnyPrefix(rel, latencyReaders()) || importName(f, modulePath+"/config") == ""
	pkg := importName(f, modulePath+"/"+interceptPkg)
	inside := strings.HasPrefix(rel, interceptPkg+"/")

	at := func(n ast.Node) string {
		p := fset.Position(n.Pos())

		return p.Filename + ":" + strconv.Itoa(p.Line)
	}

	var out []site

	for _, d := range f.Decls {
		ast.Inspect(d, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.SelectorExpr:
				name, ok := isPkgSel(n, pkg)
				if (pkg != "" && ok && name == "Delay" && !mayDelay) || (n.Sel.Name == "Latency" && !mayRead) {
					out = append(out, site{key: declKey(rel, d), pos: at(n)})
				}
			case *ast.CallExpr:
				if id, ok := n.Fun.(*ast.Ident); ok && inside && id.Name == "Delay" && !mayDelay {
					out = append(out, site{key: declKey(rel, d), pos: at(n)})
				}
			}

			return true
		})
	}

	return out
}
