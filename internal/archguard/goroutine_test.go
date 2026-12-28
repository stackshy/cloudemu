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
// background work: a go statement, time.AfterFunc, a .Go call
// (sync.WaitGroup.Go, errgroup.Group.Go), or context.AfterFunc with work of
// its own. context.AfterFunc may only end what the caller already runs: its
// function is a cancel function, or one that only closes something, gives a
// running read a deadline or wakes the waiters of a condition. The test support is outside the rule.
func TestGuardGoroutines(t *testing.T) {
	s := repo(t)
	files := prodFiles(s.files, goroutineScope(), append(goroutineOwners(), testSupport()...)...)

	checkRatchet(t, "goroutine", s.ruleSites(t, files, "", goroutineSites))
}

func TestGoroutineFixtures(t *testing.T) { checkFixtures(t, "goroutine", goroutineSites) }

func goroutineSites(fset *token.FileSet, rel string, f *ast.File) []site {
	timeName, contextName := importName(f, "time"), importName(f, "context")

	return declSites(fset, rel, f, func(n ast.Node, _ ast.Decl) bool {
		switch n := n.(type) {
		case *ast.GoStmt:
			return true
		case *ast.CallExpr:
			if name, ok := isPkgSel(n.Fun, timeName); ok {
				return name == "AfterFunc"
			}

			if name, ok := isPkgSel(n.Fun, contextName); ok {
				return name == "AfterFunc" && len(n.Args) == 2 && !endsCaller(n.Args[1])
			}

			sel, ok := n.Fun.(*ast.SelectorExpr)

			return ok && sel.Sel.Name == "Go"
		}

		return false
	})
}

// endsCaller reports whether fn, the function of a context.AfterFunc, only
// ends or wakes what its caller runs: an identifier named cancel, or a literal
// whose calls are only mutex operations, Close, Broadcast, cancel and the
// deadline of a connection.
func endsCaller(fn ast.Expr) bool {
	if id, ok := fn.(*ast.Ident); ok {
		return id.Name == "cancel"
	}

	lit, ok := fn.(*ast.FuncLit)
	if !ok {
		return false
	}

	ends := true

	ast.Inspect(lit.Body, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			switch typeName(call.Fun) {
			case "Lock", "Unlock", "Close", "close", "Broadcast", "cancel":
			case "setDeadline", "Now", "Add": // setDeadline(time.Now().Add(limit))
			default:
				ends = false
			}
		}

		return ends
	})

	return ends
}
