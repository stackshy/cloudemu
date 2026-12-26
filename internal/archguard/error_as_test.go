package archguard

import (
	"go/ast"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// TestGuardServerErrorsAsLocal keeps provider error types out of handlers: a
// provider error is a cerrors error, read with cerrors.ReasonOf and
// cerrors.DetailOf. An errors.As (or errors.AsType) target in server/** is a
// concrete type of the same package, of the standard library or of the cerrors
// package, never an interface.
func TestGuardServerErrorsAsLocal(t *testing.T) {
	s := repo(t)

	checkRatchet(t, "error_as", errorAsSites(s.packages(t, prodFiles(s.files, []string{"server/"}))))
}

func TestServerErrorsAsLocalFixtures(t *testing.T) {
	pkgFixtures(t, "error_as", errorAsSites)
}

const cerrorsPath = "github.com/stackshy/cloudemu/v2/errors"

// errorAsSites returns one site, keyed by the declaration, per errors.As
// target that is not local. A target whose type can't be read is a site.
func errorAsSites(pkgs []*goPkg) []site {
	var out []site

	for _, p := range pkgs {
		for file, f := range p.files {
			errorsName := importName(f, "errors")
			if errorsName == "" {
				continue
			}

			for _, d := range f.Decls {
				ast.Inspect(d, func(n ast.Node) bool {
					call, ok := n.(*ast.CallExpr)
					if !ok {
						return true
					}

					target, ok := errorAsTarget(d, call, errorsName)
					if ok && !localErrorType(p, f, target) {
						out = append(out, site{key: declKey(file, d), pos: p.pos(call)})
					}

					return true
				})
			}
		}
	}

	slices.SortFunc(out, func(a, b site) int { return strings.Compare(a.key+a.pos, b.key+b.pos) })

	return out
}

// errorAsTarget returns the type call looks for, nil when it can't be read.
// ok is false when call is no errors.As or errors.AsType call.
func errorAsTarget(d ast.Decl, call *ast.CallExpr, errorsName string) (typ ast.Expr, ok bool) {
	if ix, isIndex := call.Fun.(*ast.IndexExpr); isIndex {
		name, sel := isPkgSel(ix.X, errorsName)

		return ix.Index, sel && name == "AsType"
	}

	if name, sel := isPkgSel(call.Fun, errorsName); !sel || name != "As" || len(call.Args) != 2 {
		return nil, false
	}

	addr, isAddr := call.Args[1].(*ast.UnaryExpr)
	if !isAddr {
		return nil, true
	}

	id, isIdent := addr.X.(*ast.Ident)
	if !isIdent {
		return nil, true
	}

	// The last declaration before the call is the one in scope.
	ast.Inspect(d, func(n ast.Node) bool {
		vs, isVar := n.(*ast.ValueSpec)
		if isVar && vs.Pos() < call.Pos() && slices.ContainsFunc(vs.Names, func(v *ast.Ident) bool { return v.Name == id.Name }) {
			typ = vs.Type
		}

		return true
	})

	return typ, true
}

// localErrorType reports whether typ is a struct of the package, or a type of
// the standard library or the cerrors package.
func localErrorType(p *goPkg, f *ast.File, typ ast.Expr) bool {
	if star, ok := typ.(*ast.StarExpr); ok {
		typ = star.X
	}

	switch typ := typ.(type) {
	case *ast.Ident:
		return p.structType(typ.Name) != nil
	case *ast.SelectorExpr:
		pkg, ok := typ.X.(*ast.Ident)

		return ok && slices.ContainsFunc(f.Imports, func(imp *ast.ImportSpec) bool {
			imported, err := strconv.Unquote(imp.Path.Value)
			if err != nil || importName(f, imported) != pkg.Name {
				return false
			}

			root, _, _ := strings.Cut(imported, "/")

			return imported == cerrorsPath || !strings.Contains(root, ".")
		})
	default:
		return false
	}
}
