package archguard

import (
	"go/ast"
	"go/token"
	"strings"
	"testing"
)

// opDriverImport is the operations contract: records come from the
// operation stage or from a provider whose driver returns an operation.
const opDriverImport = modulePath + "/services/operations/driver"

// operationStoreScope is every layer where a store of operation records may
// hide.
func operationStoreScope() []string {
	return []string{"server/", "providers/", "services/", "features/", "internal/"}
}

// TestGuardOperationStores keeps operation records in one place, the
// registry in providers/operations: (a) no struct field or package variable
// outside it is a map or memstore.Store whose element type is named
// *Operation, *Op, *WorkRequest, *opRec, *operationRec or *persistedOp
// (operation, op and workRequest included), and no struct field named ops,
// operations or workRequests or ending in Ops, Operations or WorkRequests
// holds one; resource models that are real product resources are allow
// lines; (b) no server/** file names
// opdriver.Recorder or opdriver.Start. Lines are path:Type.field or
// path:var.name.
func TestGuardOperationStores(t *testing.T) {
	s := repo(t)
	files := prodFiles(s.files, operationStoreScope(), append([]string{"providers/operations/"}, testSupport()...)...)

	checkRatchet(t, "operation_store", s.ruleSites(t, files, "", operationStoreSites))
}

func TestOperationStoresFixtures(t *testing.T) {
	checkFixtures(t, "opstore", operationStoreSites)
}

func operationStoreSites(fset *token.FileSet, rel string, f *ast.File) []site {
	var out []site

	add := func(key, name string, typ ast.Expr, n ast.Node) {
		if elem, ok := storeElem(f, typ); ok && (isOperationName(typeName(derefType(elem))) || isOperationStoreName(name)) {
			out = append(out, site{key: rel + ":" + key, pos: position(fset, n)})
		}
	}

	for _, d := range f.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok {
			continue
		}

		for _, spec := range gd.Specs {
			switch sp := spec.(type) {
			case *ast.TypeSpec:
				st, ok := sp.Type.(*ast.StructType)
				if !ok {
					continue
				}

				for _, fl := range fields(st) {
					add(sp.Name.Name+"."+fl.name, fl.name, fl.typ, fl.node)
				}
			case *ast.ValueSpec:
				for i, id := range sp.Names {
					typ := sp.Type
					if typ == nil && i < len(sp.Values) {
						typ = valueType(sp.Values[i])
					}

					add("var."+id.Name, "", typ, id)
				}
			}
		}
	}

	if strings.HasPrefix(rel, "server/") {
		out = append(out, recorderUses(fset, rel, f)...)
	}

	return out
}

// storeElem returns the element type of a map (the innermost value of a
// nested map) or a memstore.Store.
func storeElem(f *ast.File, typ ast.Expr) (ast.Expr, bool) {
	if typ == nil {
		return nil, false
	}

	if elem, ok := isMemstore(f, typ); ok {
		return elem, true
	}

	m, ok := derefType(typ).(*ast.MapType)
	if !ok {
		return nil, false
	}

	if inner, ok := storeElem(f, m.Value); ok {
		return inner, true
	}

	return m.Value, true
}

// valueType returns the type of a make(T, ...) call or a T{...} literal.
func valueType(e ast.Expr) ast.Expr {
	switch x := e.(type) {
	case *ast.CallExpr:
		if id, ok := x.Fun.(*ast.Ident); ok && id.Name == "make" && len(x.Args) > 0 {
			return x.Args[0]
		}
	case *ast.CompositeLit:
		return x.Type
	case *ast.UnaryExpr:
		return valueType(x.X)
	}

	return nil
}

// isOperationName reports whether a stored type name is an operation
// record.
func isOperationName(name string) bool {
	for _, s := range []string{"Operation", "Op", "WorkRequest", "opRec", "operationRec", "persistedOp"} {
		if strings.HasSuffix(name, s) || name == strings.ToLower(s[:1])+s[1:] {
			return true
		}
	}

	return false
}

// isOperationStoreName reports whether a field or variable is named as a
// store of operations: ops, operations, workRequests or a name ending in
// Ops, Operations or WorkRequests.
func isOperationStoreName(name string) bool {
	for _, s := range []string{"Ops", "Operations", "WorkRequests"} {
		if strings.HasSuffix(name, s) || name == strings.ToLower(s[:1])+s[1:] {
			return true
		}
	}

	return false
}

// recorderUses returns the places a server file names opdriver.Recorder or
// opdriver.Start: records come from the operation stage, never a handler.
func recorderUses(fset *token.FileSet, rel string, f *ast.File) []site {
	op := importName(f, opDriverImport)
	if op == "" {
		return nil
	}

	return declSites(fset, rel, f, func(n ast.Node, _ ast.Decl) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return false
		}

		name, _ := isPkgSel(sel, op)

		return name == "Recorder" || name == "Start"
	})
}
