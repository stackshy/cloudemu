package archguard

import (
	"go/ast"
	"go/token"
	"slices"
	"strings"
	"testing"
)

// TestGuardNoEngineTypeAssertion keeps providers and services off the raw
// engines: they never type-assert an engine. serve hands each provider set a
// view of the engines, so a type assertion sees the view and silently misses
// what the engine offers. Optional engine interfaces (config.EngineResetter,
// config.StorageStater) are checked on the raw engines by serve. A type
// assertion counts when its operand is named like an engine or it asserts to
// one of the config engine interfaces.
func TestGuardNoEngineTypeAssertion(t *testing.T) {
	s := repo(t)
	rels := prodFiles(s.files, []string{"providers/", "services/"})

	for _, st := range s.ruleSites(t, rels, ".(", engineAssertSites) {
		t.Errorf("%s: %s type-asserts an engine", st.pos, st.key)
	}
}

func TestNoEngineTypeAssertionFixtures(t *testing.T) {
	checkFixtures(t, "enginetypeassert", engineAssertSites)
}

// engineInterfaces are the config interfaces an engine or its optional
// capabilities implement.
func engineInterfaces() []string {
	return []string{
		"CacheEngine", "ComputeEngine", "ContainerEngine", "DatabaseEngine", "EngineReconciler",
		"EngineResetter", "FunctionEngine", "StorageEngine", "StorageStater",
	}
}

// engineAssertSites returns a site, keyed path:Func, per type assertion or
// type switch on an engine.
func engineAssertSites(fset *token.FileSet, rel string, f *ast.File) []site {
	cfg := importName(f, modulePath+"/config")

	return declSites(fset, rel, f, func(n ast.Node, _ ast.Decl) bool {
		ta, ok := n.(*ast.TypeAssertExpr)
		if !ok {
			return false
		}

		if strings.Contains(strings.ToLower(lastName(ta.X)), "engine") {
			return true
		}

		if ta.Type == nil { // x.(type) in a type switch
			return false
		}

		name, ok := isPkgSel(derefType(ta.Type), cfg)

		return ok && slices.Contains(engineInterfaces(), name)
	})
}

// lastName returns the last identifier of a value expression: m for m,
// DatabaseEngine for o.opts.DatabaseEngine, engine for p.engine().
func lastName(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return x.Sel.Name
	case *ast.CallExpr:
		return lastName(x.Fun)
	case *ast.ParenExpr:
		return lastName(x.X)
	case *ast.IndexExpr:
		return lastName(x.X)
	case *ast.StarExpr:
		return lastName(x.X)
	default:
		return ""
	}
}
