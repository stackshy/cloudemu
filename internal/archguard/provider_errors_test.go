package archguard

import (
	"go/ast"
	"go/token"
	"path"
	"strconv"
	"strings"
	"testing"
)

// TestGuardProviderErrorsCarryNoHTTPStatus keeps HTTP statuses out of
// provider errors: the Server codec picks the status from the error code. It
// flags an http.Status* value inside an error composite literal (a type whose
// name contains "Err") or passed to an error constructor (a call whose name
// contains "err"), and in services/*/driver a type with a Status int field
// that implements error. Product response fields (StatusCode of an invoke
// result) are not errors and are not matched.
func TestGuardProviderErrorsCarryNoHTTPStatus(t *testing.T) {
	s := repo(t)

	sites := s.ruleSites(t, prodFiles(s.files, []string{"providers/"}), "http.Status", errorStatusSites)

	driverFiles := map[string]*ast.File{}

	for _, rel := range prodFiles(s.files, []string{"services/"}) {
		if path.Base(path.Dir(rel)) != "driver" {
			continue
		}

		f, err := s.parse(rel)
		if err != nil {
			t.Fatal(err)
		}

		driverFiles[rel] = f
	}

	checkRatchet(t, "provider_errors", append(sites, statusErrorTypes(s.fset, driverFiles)...))
}

func TestProviderErrorsFixtures(t *testing.T) {
	checkFixtures(t, "provider_errors", func(fset *token.FileSet, rel string, f *ast.File) []site {
		return append(errorStatusSites(fset, rel, f), statusErrorTypes(fset, map[string]*ast.File{rel: f})...)
	})
}

func errorStatusSites(fset *token.FileSet, rel string, f *ast.File) []site {
	httpName := importName(f, "net/http")

	var out []site

	for _, d := range f.Decls {
		ast.Inspect(d, func(n ast.Node) bool {
			var args []ast.Expr

			switch n := n.(type) {
			case *ast.CompositeLit:
				if strings.Contains(typeName(n.Type), "Err") {
					args = n.Elts
				}
			case *ast.CallExpr:
				if strings.Contains(strings.ToLower(typeName(n.Fun)), "err") {
					args = n.Args
				}
			}

			for _, a := range args {
				if kv, ok := a.(*ast.KeyValueExpr); ok {
					a = kv.Value
				}

				if name, ok := isPkgSel(a, httpName); ok && strings.HasPrefix(name, "Status") {
					p := fset.Position(a.Pos())
					out = append(out, site{key: declKey(rel, d), pos: p.Filename + ":" + strconv.Itoa(p.Line)})
				}
			}

			return true
		})
	}

	return out
}

// typeName is the last identifier of a type or callee expression.
func typeName(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return x.Sel.Name
	case *ast.StarExpr:
		return typeName(x.X)
	case *ast.IndexExpr:
		return typeName(x.X)
	default:
		return ""
	}
}

// statusErrorTypes returns the struct types with a Status int field whose
// package (the directory) gives them an Error() string method.
func statusErrorTypes(fset *token.FileSet, files map[string]*ast.File) []site {
	errorTypes := map[string]bool{} // dir + "." + type

	for rel, f := range files {
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv != nil && len(fn.Recv.List) == 1 && fn.Name.Name == "Error" {
				errorTypes[path.Dir(rel)+"."+recvType(fn.Recv.List[0].Type)] = true
			}
		}
	}

	var out []site

	for rel, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			ts, ok := n.(*ast.TypeSpec)
			if !ok || !errorTypes[path.Dir(rel)+"."+ts.Name.Name] {
				return true
			}

			if field := statusIntField(ts); field != nil {
				p := fset.Position(field.Pos())
				out = append(out, site{key: rel + ":" + ts.Name.Name, pos: p.Filename + ":" + strconv.Itoa(p.Line)})
			}

			return true
		})
	}

	return out
}

func statusIntField(ts *ast.TypeSpec) *ast.Field {
	st, ok := ts.Type.(*ast.StructType)
	if !ok {
		return nil
	}

	for _, field := range st.Fields.List {
		id, ok := field.Type.(*ast.Ident)
		if !ok || id.Name != "int" {
			continue
		}

		for _, name := range field.Names {
			if name.Name == "Status" {
				return field
			}
		}
	}

	return nil
}
