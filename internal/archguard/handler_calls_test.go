package archguard

import (
	"go/ast"
	"go/token"
	"regexp"
	"strconv"
	"testing"
)

var driverImport = regexp.MustCompile(`^github\.com/stackshy/cloudemu/v2/services/[^/]+/driver$`)

// TestGuardHandlersCallNoOtherService keeps one handler on one service: (a)
// a struct in server/** holds driver interfaces of at most one
// services/*/driver package, unless an allow line names one cloud API that
// spans drivers; (b) no .Handlers() call outside server/server.go, so no
// handler reaches into another.
func TestGuardHandlersCallNoOtherService(t *testing.T) {
	s := repo(t)
	files := prodFiles(s.files, []string{"server/"}, "server/server.go")

	sites := s.ruleSites(t, files, "/driver\"", multiDriverStructs)
	sites = append(sites, s.ruleSites(t, files, ".Handlers()", handlersCalls)...)

	checkRatchet(t, "handler_calls", sites)
}

func TestHandlersCallNoOtherServiceFixtures(t *testing.T) {
	checkFixtures(t, "handler_calls", func(fset *token.FileSet, rel string, f *ast.File) []site {
		return append(multiDriverStructs(fset, rel, f), handlersCalls(fset, rel, f)...)
	})
}

// multiDriverStructs returns the struct types whose fields come from two or
// more services/*/driver packages, keyed path:Type.
func multiDriverStructs(fset *token.FileSet, rel string, f *ast.File) []site {
	drivers := map[string]bool{}

	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil || !driverImport.MatchString(p) {
			continue
		}

		drivers[importName(f, p)] = true
	}

	var out []site

	ast.Inspect(f, func(n ast.Node) bool {
		ts, ok := n.(*ast.TypeSpec)
		if !ok {
			return true
		}

		st, ok := ts.Type.(*ast.StructType)
		if !ok {
			return true
		}

		used := map[string]bool{}

		for _, field := range st.Fields.List {
			typ := field.Type
			if star, ok := typ.(*ast.StarExpr); ok {
				typ = star.X
			}

			if sel, ok := typ.(*ast.SelectorExpr); ok {
				if x, ok := sel.X.(*ast.Ident); ok && drivers[x.Name] {
					used[x.Name] = true
				}
			}
		}

		if len(used) > 1 {
			p := fset.Position(ts.Pos())
			out = append(out, site{key: rel + ":" + ts.Name.Name, pos: p.Filename + ":" + strconv.Itoa(p.Line)})
		}

		return true
	})

	return out
}

func handlersCalls(fset *token.FileSet, rel string, f *ast.File) []site {
	return declSites(fset, rel, f, func(n ast.Node, _ ast.Decl) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) != 0 {
			return false
		}

		sel, ok := call.Fun.(*ast.SelectorExpr)

		return ok && sel.Sel.Name == "Handlers"
	})
}
