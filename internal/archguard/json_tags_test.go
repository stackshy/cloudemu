package archguard

import (
	"go/ast"
	"go/token"
	"go/types"
	"slices"
	"strings"
	"testing"
)

// TestGuardNoJSONInTags keeps a resource's state in typed driver fields: no
// server/** function stores JSON text under a named key of a string map, which
// is how a handler hides state in a driver's Tags. JSON text is string(b) of
// a json.Marshal result, what a helper named encode...JSON... or marshal...
// returns, or a variable that holds one of them. An annotation (key ann...) is
// wire data, not a tag.
func TestGuardNoJSONInTags(t *testing.T) {
	s := repo(t)

	checkRatchet(t, "json_tags", s.ruleSites(t, prodFiles(s.files, []string{"server/"}, testSupport()...), "", jsonTagSites))
}

func TestNoJSONInTagsFixtures(t *testing.T) {
	checkFixtures(t, "json_tags", jsonTagSites)
}

func jsonTagSites(fset *token.FileSet, rel string, f *ast.File) []site {
	var out []site

	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}

		held := jsonHolders(fn)

		add := func(key, value ast.Expr) {
			switch k := key.(type) {
			case *ast.Ident:
				if strings.HasPrefix(k.Name, "ann") {
					return
				}
			case *ast.SelectorExpr:
			default:
				return
			}

			if held.isText(value) {
				out = append(out, site{key: declKey(rel, fn), pos: position(fset, value)})
			}
		}

		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.AssignStmt:
				for i, l := range x.Lhs {
					if ix, ok := l.(*ast.IndexExpr); ok && len(x.Lhs) == len(x.Rhs) {
						add(ix.Index, x.Rhs[i])
					}
				}
			case *ast.CompositeLit:
				if m, ok := x.Type.(*ast.MapType); !ok || types.ExprString(m.Value) != "string" {
					return true
				}

				for _, e := range x.Elts {
					if kv, ok := e.(*ast.KeyValueExpr); ok {
						add(kv.Key, kv.Value)
					}
				}
			}

			return true
		})
	}

	return out
}

// jsonVars are the variables of a function that hold JSON bytes or text.
type jsonVars struct{ bytes, text []string }

func jsonHolders(fn *ast.FuncDecl) *jsonVars {
	v := &jsonVars{}

	ast.Inspect(fn.Body, func(n ast.Node) bool {
		as, ok := n.(*ast.AssignStmt)
		if !ok || len(as.Rhs) != 1 {
			return true
		}

		name, ok := as.Lhs[0].(*ast.Ident)
		if !ok {
			return true
		}

		if call, ok := as.Rhs[0].(*ast.CallExpr); ok && types.ExprString(call.Fun) == "json.Marshal" {
			v.bytes = append(v.bytes, name.Name)
		} else if v.isText(as.Rhs[0]) {
			v.text = append(v.text, name.Name)
		}

		return true
	})

	return v
}

func (v *jsonVars) isText(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.Ident:
		return slices.Contains(v.text, x.Name)
	case *ast.CallExpr:
		name := types.ExprString(x.Fun)
		if name == "string" && len(x.Args) == 1 {
			b, ok := x.Args[0].(*ast.Ident)

			return ok && slices.Contains(v.bytes, b.Name)
		}

		name = name[strings.LastIndex(name, ".")+1:]

		return strings.HasPrefix(name, "encode") && strings.Contains(name, "JSON") || strings.HasPrefix(name, "marshal")
	}

	return false
}
