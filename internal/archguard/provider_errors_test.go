package archguard

import (
	"go/ast"
	"go/token"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestGuardProviderErrorsCarryNoHTTPStatus keeps HTTP statuses and wire error
// names out of provider errors: a provider returns a cerrors code and the
// Server codec picks the status and the wire name from it. It flags an
// http.Status* value or an int literal from 400 to 599 inside an error
// composite literal (a type whose name contains "Err") or passed to an error
// constructor (a call whose name contains "err"), and in providers/** and
// services/*/driver an error type (a struct whose package gives it an
// Error() string method) with an int field named like Status, StatusCode or
// HTTPStatus, or a string field named like Code, ErrorCode, ARMCode or
// Exception that carries the wire name. Product response fields (StatusCode
// of an invoke result) are not errors and are not matched. A file with an F3
// line keys one line for its error type, so every Code<X> wire name it
// declares must be named by an F3 row of the Deferrals table that cites the
// file: a new wire name grows the debt and is listed for the codec.
func TestGuardProviderErrorsCarryNoHTTPStatus(t *testing.T) {
	s := repo(t)

	providerFiles := prodFiles(s.files, []string{"providers/"})
	sites := s.ruleSites(t, providerFiles, "", errorStatusSites)

	typeFiles := map[string]*ast.File{}

	for _, rel := range prodFiles(s.files, []string{"providers/", "services/"}) {
		if strings.HasPrefix(rel, "services/") && path.Base(path.Dir(rel)) != "driver" {
			continue
		}

		f, err := s.parse(rel)
		if err != nil {
			t.Fatal(err)
		}

		typeFiles[rel] = f
	}

	checkRatchet(t, "provider_errors", append(sites, wireErrorTypes(s.fset, typeFiles)...))

	for _, msg := range undeferredWireCodes(t, s) {
		t.Error(msg)
	}
}

// undeferredWireCodes returns a message for each Code<X> string constant of a
// file with an F3 line in testdata/provider_errors.txt that no F3 Deferrals
// row names in backticks with the file in its Where.
func undeferredWireCodes(t *testing.T, s *source) []string {
	t.Helper()

	lines, err := readRatchet(filepath.Join("testdata", "provider_errors.txt"))
	if err != nil {
		t.Fatal(err)
	}

	deferrals, err := servetest.Deferrals()
	if err != nil {
		t.Fatal(err)
	}

	var out []string

	seen := map[string]bool{}

	for _, l := range lines {
		file := siteFile(l.Path)
		if l.Issue != "F3" || seen[file] {
			continue
		}

		seen[file] = true

		f, err := s.parse(file)
		if err != nil {
			t.Fatal(err)
		}

		for _, code := range wireCodeConsts(f) {
			if !deferralNames(deferrals, file, code) {
				out = append(out, file+": wire error name "+strconv.Quote(code)+" is in no F3 row of the Deferrals table in "+
					servetest.ArchitectureDoc+" that cites the file; name it in that row (`"+code+"`) so WS3-10 or WS3-11 moves it into the codec")
			}
		}
	}

	return out
}

// wireCodeConsts returns the values of the exported Code<X> string constants
// of f.
func wireCodeConsts(f *ast.File) []string {
	var out []string

	for _, d := range f.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Tok != token.CONST {
			continue
		}

		for _, spec := range g.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}

			for i, name := range vs.Names {
				if !strings.HasPrefix(name.Name, "Code") || !name.IsExported() || i >= len(vs.Values) {
					continue
				}

				if lit, ok := vs.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
					if v, err := strconv.Unquote(lit.Value); err == nil {
						out = append(out, v)
					}
				}
			}
		}
	}

	return out
}

// deferralNames reports whether an F3 Deferrals row cites file in its Where
// and names code in backticks.
func deferralNames(deferrals []servetest.Deferral, file, code string) bool {
	for _, d := range deferrals {
		if d.Issue == "F3" && strings.Contains(d.Where, file+":") && strings.Contains(d.What, "`"+code+"`") {
			return true
		}
	}

	return false
}

func TestProviderErrorsFixtures(t *testing.T) {
	checkFixtures(t, "provider_errors", func(fset *token.FileSet, rel string, f *ast.File) []site {
		return append(errorStatusSites(fset, rel, f), wireErrorTypes(fset, map[string]*ast.File{rel: f})...)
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

				if name, ok := isPkgSel(a, httpName); (ok && strings.HasPrefix(name, "Status")) || errorStatusLit(a) {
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

// errorStatusLit reports whether e is an int literal from 400 to 599, an HTTP
// error status written as a number.
func errorStatusLit(e ast.Expr) bool {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.INT {
		return false
	}

	n, err := strconv.Atoi(lit.Value)

	return err == nil && n >= 400 && n <= 599
}

// wireErrorTypes returns, for each struct type whose package (the directory)
// gives it an Error() string method, its fields that carry an HTTP status
// (an int named like status) or a wire error name (a string named like code
// or exception). Each field is a site keyed path:Type.
func wireErrorTypes(fset *token.FileSet, files map[string]*ast.File) []site {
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

			st, ok := ts.Type.(*ast.StructType)
			if !ok {
				return true
			}

			for _, fd := range fields(st) {
				if wireErrorField(fd) {
					p := fset.Position(fd.node.Pos())
					out = append(out, site{key: rel + ":" + ts.Name.Name, pos: p.Filename + ":" + strconv.Itoa(p.Line)})
				}
			}

			return true
		})
	}

	return out
}

// wireErrorField reports whether a field of an error type carries an HTTP
// status (an int whose name contains "status") or a wire error name (a string
// whose name contains "code" or "exception").
func wireErrorField(fd field) bool {
	id, ok := fd.typ.(*ast.Ident)
	if !ok {
		return false
	}

	name := strings.ToLower(fd.name)

	switch id.Name {
	case "int":
		return strings.Contains(name, "status")
	case "string":
		return strings.Contains(name, "code") || strings.Contains(name, "exception")
	}

	return false
}
