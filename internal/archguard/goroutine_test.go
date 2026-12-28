package archguard

import (
	"go/ast"
	"go/token"
	"strings"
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

// readOnlyWork are the files whose background work runs outside the writer
// gate of serve, with the reason: it changes no saved state.
func readOnlyWork() map[string]string {
	return map[string]string{
		"providers/aws/cloudwatchlogs/cloudwatchlogs.go": "Live Tail sessions read log events; a session is not in a snapshot",
		"providers/kubernetes/pod_exec.go":               "drains the stdin of a synthetic exec session",
		"providers/kubernetes/watch.go":                  "copies events to a watcher; a watch is not in a snapshot",
		"server/serverkit/install.go":                    "closes a provider set that new state already replaced",
	}
}

// TestGuardBackgroundWorkEntersGate checks that background work which can
// change state is a writer of the serve gate, so a snapshot never holds half
// of a step. A lifecycle.Pool enters it by itself. A file that uses a bare
// lifecycle.Group enters it with EnterOwned, and a ReadOnly pool or a Group
// that does not is in readOnlyWork.
func TestGuardBackgroundWorkEntersGate(t *testing.T) {
	s := repo(t)
	files := prodFiles(s.files, goroutineScope(), append(goroutineOwners(), testSupport()...)...)
	readOnly := readOnlyWork()

	for _, x := range s.ruleSites(t, files, "", ungatedWorkSites) {
		rel, _, _ := strings.Cut(x.key, ":")
		if _, ok := readOnlyWork()[rel]; !ok {
			t.Errorf("%s: background work outside the writer gate: use a lifecycle.Pool, or enter the gate with EnterOwned", x.pos)
		}

		delete(readOnly, rel)
	}

	for rel := range readOnly {
		t.Errorf("readOnlyWork names %s, which has no such work: delete the line", rel)
	}
}

func TestGateFixtures(t *testing.T) { checkFixtures(t, "background_gate", ungatedWorkSites) }

// ungatedWorkSites returns every lifecycle.NewGroup of a file that never calls
// EnterOwned, and every lifecycle.ReadOnly.
func ungatedWorkSites(fset *token.FileSet, rel string, f *ast.File) []site {
	pkg := importName(f, "github.com/stackshy/cloudemu/v2/internal/lifecycle")
	entersGate := false

	ast.Inspect(f, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "EnterOwned" {
			entersGate = true
		}

		return true
	})

	return declSites(fset, rel, f, func(n ast.Node, _ ast.Decl) bool {
		e, ok := n.(ast.Expr)
		if !ok {
			return false
		}

		name, ok := isPkgSel(e, pkg)

		return ok && (name == "ReadOnly" || name == "NewGroup" && !entersGate)
	})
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
