package archguard

import (
	"go/ast"
	"go/token"
	"path"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const jsonPath = "encoding/json"

// TestGuardSnapshotDecode keeps a restored resource the same as the saved one.
// encoding/json writes a nil json.RawMessage as null and reads that back as the
// four bytes "null", so a reader would report a field nobody set.
// memstore.Decode turns it back into nil, and Store.LoadSnapshot, Store.Thaw
// and Segment.Decode go through it. So code that restores a snapshot (a method
// with a snapshot.Segment, or a file named *snapshot*) must not call
// json.Unmarshal on a type that reaches a json.RawMessage field without
// omitempty.
func TestGuardSnapshotDecode(t *testing.T) {
	s := repo(t)

	for _, st := range snapshotDecodeSites(s.packages(t, prodFiles(s.files, storageScope()))) {
		t.Errorf("%s: %s decodes a json.RawMessage field with json.Unmarshal: use Segment.Decode or memstore.Decode", st.pos, st.key)
	}
}

func TestSnapshotDecodeFixtures(t *testing.T) {
	pkgFixtures(t, "snapshotdecode", snapshotDecodeSites)
}

// snapshotDecodeSites returns the json.Unmarshal calls of restoring code whose
// target loses a nil json.RawMessage.
func snapshotDecodeSites(pkgs []*goPkg) []site {
	w := &rawWalk{byPath: map[string]*goPkg{}}
	for _, p := range pkgs {
		w.byPath[modulePath+"/"+p.dir] = p
	}

	var out []site

	for _, p := range pkgs {
		for rel, f := range p.files {
			json := importName(f, jsonPath)

			for _, d := range f.Decls {
				fn, ok := d.(*ast.FuncDecl)
				if !ok || fn.Body == nil || !restores(rel, f, fn) {
					continue
				}

				ast.Inspect(fn.Body, func(n ast.Node) bool {
					call, ok := n.(*ast.CallExpr)
					if !ok || len(call.Args) != 2 {
						return true
					}

					if name, ok := isPkgSel(call.Fun, json); !ok || name != "Unmarshal" {
						return true
					}

					if typ := targetType(fn, call.Args[1]); typ != nil && w.reaches(p, f, typ, map[string]bool{}) {
						out = append(out, site{key: declKey(rel, d), pos: p.pos(call)})
					}

					return true
				})
			}
		}
	}

	return out
}

// restores reports whether fn is part of restoring a snapshot.
func restores(rel string, f *ast.File, fn *ast.FuncDecl) bool {
	if strings.Contains(path.Base(rel), "snapshot") {
		return true
	}

	pkg := importName(f, modulePath+"/internal/snapshot")

	return slices.ContainsFunc(fn.Type.Params.List, func(p *ast.Field) bool {
		name, ok := isPkgSel(p.Type, pkg)

		return ok && name == "Segment"
	})
}

// targetType returns the declared type of the local variable e points to, nil
// when fn does not declare it with one.
func targetType(fn *ast.FuncDecl, e ast.Expr) ast.Expr {
	ptr, ok := e.(*ast.UnaryExpr)
	if !ok || ptr.Op != token.AND {
		return nil
	}

	id, ok := ptr.X.(*ast.Ident)
	if !ok {
		return nil
	}

	var typ ast.Expr

	ast.Inspect(fn.Body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.ValueSpec:
			if slices.ContainsFunc(x.Names, func(i *ast.Ident) bool { return i.Name == id.Name }) {
				typ = x.Type
			}
		case *ast.AssignStmt:
			if l, ok := x.Lhs[0].(*ast.Ident); ok && x.Tok == token.DEFINE && l.Name == id.Name {
				if lit, ok := x.Rhs[0].(*ast.CompositeLit); ok {
					typ = lit.Type
				}
			}
		}

		return true
	})

	return typ
}

// rawWalk looks for a json.RawMessage field that is always written.
type rawWalk struct {
	byPath map[string]*goPkg
}

// reaches reports whether the type e of package p, written in f, holds such a
// field. seen holds the named types on the way.
func (w *rawWalk) reaches(p *goPkg, f *ast.File, e ast.Expr, seen map[string]bool) bool {
	switch x := e.(type) {
	case *ast.StarExpr:
		return w.reaches(p, f, x.X, seen)
	case *ast.ArrayType:
		return w.reaches(p, f, x.Elt, seen)
	case *ast.MapType:
		return w.reaches(p, f, x.Value, seen)
	case *ast.StructType:
		return slices.ContainsFunc(x.Fields.List, func(fl *ast.Field) bool {
			return isRaw(f, fl.Type) && !omitted(fl) || w.reaches(p, f, fl.Type, seen)
		})
	case *ast.Ident:
		return w.named(p, x.Name, seen)
	case *ast.SelectorExpr:
		if pkg, ok := x.X.(*ast.Ident); ok {
			if q := w.byPath[importPath(f, pkg.Name)]; q != nil {
				return w.named(q, x.Sel.Name, seen)
			}
		}
	}

	return false
}

func (w *rawWalk) named(p *goPkg, name string, seen map[string]bool) bool {
	ts, key := p.types[name], p.dir+"."+name
	if ts == nil || seen[key] {
		return false
	}

	seen[key] = true

	return w.reaches(p, p.file(name), ts.Type, seen)
}

func isRaw(f *ast.File, e ast.Expr) bool {
	name, ok := isPkgSel(e, importName(f, jsonPath))

	return ok && name == "RawMessage"
}

// omitted reports whether a nil value of the field is not written.
func omitted(fl *ast.Field) bool {
	if fl.Tag == nil {
		return false
	}

	tag, err := strconv.Unquote(fl.Tag.Value)
	if err != nil {
		return false
	}

	name, opts, _ := strings.Cut(reflect.StructTag(tag).Get("json"), ",")

	return name == "-" || strings.Contains(opts, "omitempty")
}
