package archguard

import (
	"go/ast"
	"go/token"
	"path"
	"regexp"
	"slices"
	"strconv"
	"testing"
)

var driverImport = regexp.MustCompile(`^github\.com/stackshy/cloudemu/v2/services/[^/]+/driver$`)

// TestGuardHandlersCallNoOtherService keeps one handler on one service: (a)
// a struct in server/** holds driver interfaces of at most one
// services/*/driver package, unless an allow line names one cloud API that
// spans drivers; (b) outside package server, no type assertion over the
// elements of a []server.Handler, or of a generic slice a handler list is
// passed as, so no code reaches into other handlers through the list.
func TestGuardHandlersCallNoOtherService(t *testing.T) {
	s := repo(t)
	files := prodFiles(s.files, []string{"server/"}, "server/server.go")
	outsideServer := slices.DeleteFunc(slices.Clone(files), func(rel string) bool { return path.Dir(rel) == "server" })

	sites := s.ruleSites(t, files, "/driver\"", multiDriverStructs)
	sites = append(sites, s.ruleSites(t, outsideServer, ".(", handlerAssertions)...)

	checkRatchet(t, "handler_calls", sites)
}

func TestHandlersCallNoOtherServiceFixtures(t *testing.T) {
	checkFixtures(t, "handler_calls", func(fset *token.FileSet, rel string, f *ast.File) []site {
		return append(multiDriverStructs(fset, rel, f), handlerAssertions(fset, rel, f)...)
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

// handlerAssertions returns a site for every type assertion, type switch
// included, on an element of a handler list: a range value or an index of a
// []server.Handler, or of a []H with H a type parameter of the function.
func handlerAssertions(fset *token.FileSet, rel string, f *ast.File) []site {
	serverName := importName(f, modulePath+"/server")

	var out []site

	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}

		lists := handlerLists(fn, serverName)
		if len(lists) == 0 {
			continue
		}

		elems := rangeValues(fn.Body, lists)

		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if ta, ok := n.(*ast.TypeAssertExpr); ok && isHandlerElem(ta.X, lists, elems) {
				p := fset.Position(ta.Pos())
				out = append(out, site{key: declKey(rel, d), pos: p.Filename + ":" + strconv.Itoa(p.Line)})
			}

			return true
		})
	}

	return out
}

// handlerLists names the handler lists of fn: parameters, var declarations
// and composite literals of type []server.Handler or []H for a type
// parameter H of fn.
func handlerLists(fn *ast.FuncDecl, serverName string) map[string]bool {
	typeParams := map[string]bool{}

	if fn.Type.TypeParams != nil {
		for _, field := range fn.Type.TypeParams.List {
			for _, name := range field.Names {
				typeParams[name.Name] = true
			}
		}
	}

	isList := func(e ast.Expr) bool {
		arr, ok := e.(*ast.ArrayType)
		if !ok || arr.Len != nil {
			return false
		}

		if id, isIdent := arr.Elt.(*ast.Ident); isIdent {
			return typeParams[id.Name]
		}

		name, isSel := isPkgSel(arr.Elt, serverName)

		return isSel && name == "Handler"
	}

	lists := map[string]bool{}

	for _, field := range fn.Type.Params.List {
		if isList(field.Type) {
			for _, name := range field.Names {
				lists[name.Name] = true
			}
		}
	}

	ast.Inspect(fn.Body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.ValueSpec:
			if x.Type != nil && isList(x.Type) {
				for _, name := range x.Names {
					lists[name.Name] = true
				}
			}
		case *ast.AssignStmt:
			for i, rhs := range x.Rhs {
				if lit, ok := rhs.(*ast.CompositeLit); ok && i < len(x.Lhs) && isList(lit.Type) {
					if id, isIdent := x.Lhs[i].(*ast.Ident); isIdent {
						lists[id.Name] = true
					}
				}
			}
		}

		return true
	})

	return lists
}

// rangeValues names the value variables of the range loops over a list.
func rangeValues(body *ast.BlockStmt, lists map[string]bool) map[string]bool {
	elems := map[string]bool{}

	ast.Inspect(body, func(n ast.Node) bool {
		rs, ok := n.(*ast.RangeStmt)
		if !ok {
			return true
		}

		if x, isIdent := rs.X.(*ast.Ident); isIdent && lists[x.Name] {
			if v, isValue := rs.Value.(*ast.Ident); isValue {
				elems[v.Name] = true
			}
		}

		return true
	})

	return elems
}

// isHandlerElem reports whether e is a list element: a range value, any(v)
// of one, or an index of a list.
func isHandlerElem(e ast.Expr, lists, elems map[string]bool) bool {
	if call, ok := e.(*ast.CallExpr); ok && len(call.Args) == 1 {
		if fn, isIdent := call.Fun.(*ast.Ident); isIdent && fn.Name == "any" {
			e = call.Args[0]
		}
	}

	switch x := e.(type) {
	case *ast.Ident:
		return elems[x.Name]
	case *ast.IndexExpr:
		id, ok := x.X.(*ast.Ident)

		return ok && lists[id.Name]
	default:
		return false
	}
}
