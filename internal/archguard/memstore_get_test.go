package archguard

import (
	"go/ast"
	"maps"
	"slices"
	"testing"
)

// TestGuardNoWriteThroughGet keeps stored values behind the store's lock: a
// variable bound from <x>.<field>.Get(...), where the field is a
// memstore.Store of pointers, is never the root of an assignment, ++, --,
// delete or clear. Such a write changes the shared value outside the lock,
// so a concurrent reader or a snapshot sees it half done. Scope:
// providers/** and services/**. Lines are path:Func or path:Type.Method.
func TestGuardNoWriteThroughGet(t *testing.T) {
	s := repo(t)
	pkgs := s.packages(t, prodFiles(s.files, []string{"providers/", "services/"}))

	var sites []site
	for _, p := range pkgs {
		sites = append(sites, writeThroughGetSites(p)...)
	}

	checkRatchet(t, "memstore_get", sites)
}

func TestNoWriteThroughGetFixtures(t *testing.T) {
	pkgFixtures(t, "memget", func(pkgs []*goPkg) []site {
		var out []site
		for _, p := range pkgs {
			out = append(out, writeThroughGetSites(p)...)
		}

		return out
	})
}

// pointerStores returns, per struct type, the fields that are a
// memstore.Store of pointers, and the union of those field names.
func pointerStores(p *goPkg) (map[string]map[string]bool, map[string]bool) {
	byType, anyType := map[string]map[string]bool{}, map[string]bool{}

	for name := range p.types {
		for _, f := range fields(p.structType(name)) {
			elem, ok := isMemstore(p.file(name), f.typ)
			if _, isPtr := elem.(*ast.StarExpr); !ok || !isPtr {
				continue
			}

			if byType[name] == nil {
				byType[name] = map[string]bool{}
			}

			byType[name][f.name], anyType[f.name] = true, true
		}
	}

	return byType, anyType
}

func writeThroughGetSites(p *goPkg) []site {
	byType, anyType := pointerStores(p)
	if len(anyType) == 0 {
		return nil
	}

	var out []site

	for _, rel := range slices.Sorted(maps.Keys(p.files)) {
		for _, d := range p.files[rel].Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}

			m := storeMatch{anyStore: anyType}
			if fn.Recv != nil && len(fn.Recv.List) > 0 {
				m.recv, m.own = recvName(fn), byType[recvType(fn.Recv.List[0].Type)]
			}

			for _, w := range getWrites(fn.Body, m) {
				out = append(out, site{key: declKey(rel, fn), pos: p.pos(w)})
			}
		}
	}

	return out
}

// storeMatch says which <x>.<field> is a pointer store: through the method
// receiver only the receiver type's own pointer stores; through anything
// else, any pointer store field of the package.
type storeMatch struct {
	recv     string
	own      map[string]bool
	anyStore map[string]bool
}

// getWrites returns the writes in body rooted at a variable bound from a
// pointer store's Get.
func getWrites(body *ast.BlockStmt, m storeMatch) []ast.Node {
	bound := map[string]bool{}

	ast.Inspect(body, func(n ast.Node) bool {
		as, ok := n.(*ast.AssignStmt)
		if !ok || len(as.Rhs) != 1 || len(as.Lhs) == 0 {
			return true
		}

		if id, ok := as.Lhs[0].(*ast.Ident); ok && id.Name != "_" && m.isPointerGet(as.Rhs[0]) {
			bound[id.Name] = true
		}

		return true
	})

	if len(bound) == 0 {
		return nil
	}

	var out []ast.Node

	ast.Inspect(body, func(n ast.Node) bool {
		ws, _ := writes(n)
		for _, w := range ws {
			if _, bare := w.(*ast.Ident); bare {
				continue
			}

			if base, _ := selectorChain(w); bound[base] {
				out = append(out, n)
			}
		}

		return true
	})

	return out
}

// isPointerGet reports whether e is <x>.<field>.Get(...) for a pointer store.
func (m storeMatch) isPointerGet(e ast.Expr) bool {
	call, ok := e.(*ast.CallExpr)
	if !ok {
		return false
	}

	get, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || get.Sel.Name != "Get" {
		return false
	}

	field, ok := get.X.(*ast.SelectorExpr)
	if !ok {
		return false
	}

	if x, ok := field.X.(*ast.Ident); ok && m.recv != "" && x.Name == m.recv {
		return m.own[field.Sel.Name]
	}

	return m.anyStore[field.Sel.Name]
}
