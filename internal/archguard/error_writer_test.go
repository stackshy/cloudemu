package archguard

import (
	"go/ast"
	"go/token"
	"path"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const (
	statusParam = "status"
	// errorsFile is where a service keeps its error tables.
	errorsFile = "errors.go"
)

// TestGuardErrorStatusThroughCodec keeps the status of an error in the tables
// of the codecs. In the handlers it flags a WriteHeader with a constant from 400
// up, an http.Error, and an http.Status* from 400 up passed to a function of
// server/wire or put in an Entry of a codec outside errors.go. In server/wire it
// flags an exported error writer that takes a status. A handler returns a
// cerrors value and its codec looks the status up. The ratchet counts the sites
// of a file.
func TestGuardErrorStatusThroughCodec(t *testing.T) {
	s := repo(t)

	handlers := prodFiles(s.files, []string{
		"server/aws/", "server/azure/", "server/gcp/", "server/oci/", "server/openshift/", "server/kubernetes/",
	})
	sites := s.ruleSites(t, handlers, "", errorStatusCalls)
	sites = append(sites, s.ruleSites(t, prodFiles(s.files, []string{"server/wire/"}), "", statusTakingWriters)...)

	checkRatchet(t, "error_writer", sites)
}

func TestErrorStatusThroughCodecFixtures(t *testing.T) {
	checkFixtures(t, "error_writer", func(fset *token.FileSet, rel string, f *ast.File) []site {
		return append(errorStatusCalls(fset, rel, f), statusTakingWriters(fset, rel, f)...)
	})
}

// errorStatusCalls are the calls of a handler file that choose an error status.
func errorStatusCalls(fset *token.FileSet, rel string, f *ast.File) []site {
	httpName := importName(f, "net/http")
	codecs := wireImports(f)

	var out []site

	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.CallExpr:
			if choosesErrorStatus(n, httpName, codecs) {
				out = append(out, fileSite(fset, rel, n))
			}
		case *ast.CompositeLit:
			if path.Base(rel) != errorsFile && entryWithStatus(n, httpName, codecs) {
				out = append(out, fileSite(fset, rel, n))
			}
		}

		return true
	})

	return out
}

func choosesErrorStatus(call *ast.CallExpr, httpName string, codecs map[string]bool) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}

	if name, ok := isPkgSel(sel, httpName); ok {
		return name == "Error"
	}

	pkg, ok := sel.X.(*ast.Ident)
	if sel.Sel.Name != "WriteHeader" && (!ok || !codecs[pkg.Name]) {
		return false
	}

	return slices.ContainsFunc(call.Args, func(a ast.Expr) bool { return isErrorStatus(a, httpName) })
}

// entryWithStatus reports whether lit is the Entry of a codec with a constant
// error status.
func entryWithStatus(lit *ast.CompositeLit, httpName string, codecs map[string]bool) bool {
	sel, ok := lit.Type.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Entry" {
		return false
	}

	if pkg, ok := sel.X.(*ast.Ident); !ok || !codecs[pkg.Name] {
		return false
	}

	return slices.ContainsFunc(lit.Elts, func(e ast.Expr) bool {
		if kv, ok := e.(*ast.KeyValueExpr); ok {
			e = kv.Value
		}

		return isErrorStatus(e, httpName)
	})
}

func isErrorStatus(e ast.Expr, httpName string) bool {
	name, ok := isPkgSel(e, httpName)

	return (ok && errorStatusName(name)) || errorStatusLit(e)
}

// errorStatusName reports whether name is an http.Status* constant from 400 up.
// The others are named here because they are few and do not change.
func errorStatusName(name string) bool {
	if !strings.HasPrefix(name, "Status") {
		return false
	}

	switch name {
	case "StatusContinue", "StatusSwitchingProtocols", "StatusProcessing", "StatusEarlyHints",
		"StatusOK", "StatusCreated", "StatusAccepted", "StatusNonAuthoritativeInfo", "StatusNoContent",
		"StatusResetContent", "StatusPartialContent", "StatusMultiStatus", "StatusAlreadyReported", "StatusIMUsed",
		"StatusMultipleChoices", "StatusMovedPermanently", "StatusFound", "StatusSeeOther", "StatusNotModified",
		"StatusUseProxy", "StatusTemporaryRedirect", "StatusPermanentRedirect", "StatusText":
		return false
	}

	return true
}

// wireImports are the names f uses for the packages of server/wire.
func wireImports(f *ast.File) map[string]bool {
	out := map[string]bool{}

	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err == nil && (p == wireImport || strings.HasPrefix(p, wireImport+"/")) {
			out[importName(f, p)] = true
		}
	}

	return out
}

// statusTakingWriters are the exported error writers of f with a status
// parameter.
func statusTakingWriters(fset *token.FileSet, rel string, f *ast.File) []site {
	if !strings.HasPrefix(rel, "server/wire/") {
		return nil
	}

	var out []site

	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || !fn.Name.IsExported() || !strings.Contains(fn.Name.Name, "Err") {
			continue
		}

		for _, p := range fn.Type.Params.List {
			if t, ok := p.Type.(*ast.Ident); ok && t.Name == "int" && namesStatus(p.Names) {
				out = append(out, fileSite(fset, rel, fn))
			}
		}
	}

	return out
}

func namesStatus(names []*ast.Ident) bool {
	for _, n := range names {
		if strings.Contains(strings.ToLower(n.Name), statusParam) {
			return true
		}
	}

	return false
}

func fileSite(fset *token.FileSet, rel string, n ast.Node) site {
	p := fset.Position(n.Pos())

	return site{key: rel, pos: p.Filename + ":" + strconv.Itoa(p.Line)}
}
