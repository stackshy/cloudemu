package archguard

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"slices"
	"strconv"
	"strings"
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

// TestGuardCloneStoresNoWriteThroughGet has no ratchet. A store of a type
// listed in internal/clonegen/types.txt hands Update, UpdateOrDelete and
// Mutate a clone, so a write on the value Get returned lands on a record the
// next clone writer replaces: the write is lost (a started VM reads stopped).
// Every write to such a store goes through Update or Mutate. The guard also
// flags a call that hands the value to a same-package helper that writes it.
func TestGuardCloneStoresNoWriteThroughGet(t *testing.T) {
	s := repo(t)
	cloners := clonerTypes(t, s)
	pkgs := s.packages(t, prodFiles(s.files, []string{"providers/", "services/"}))

	for _, p := range pkgs {
		for _, st := range cloneStoreWriteSites(p, cloners[p.dir]) {
			t.Errorf("%s: %s writes a value from Get of a clone-on-write store: write through Update or Mutate", st.pos, st.key)
		}
	}
}

// TestCloneStoresWriteThroughGetFixture proves the strict rule flags a write
// through Get only for the store of a listed type.
func TestCloneStoresWriteThroughGetFixture(t *testing.T) {
	const src = `package p

import "github.com/stackshy/cloudemu/v2/internal/memstore"

type vm struct{ state string }
type disk struct{ size int }

type Mock struct {
	vms   *memstore.Store[*vm]
	disks *memstore.Store[*disk]
}

func (m *Mock) Start(id string) {
	v, _ := m.vms.Get(id)
	v.state = "running"

	d, _ := m.disks.Get(id)
	d.size = 2

	m.vms.Update(id, func(cur *vm) *vm { cur.state = "stopped"; return cur })
}
`

	fset := token.NewFileSet()

	f, err := parser.ParseFile(fset, "p/p.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}

	got := cloneStoreWriteSites(newGoPkg(fset, "p", map[string]*ast.File{"p/p.go": f}), map[string]bool{"vm": true})
	if len(got) != 1 || got[0].pos != "p/p.go:15" {
		t.Fatalf("sites = %v, want only the vm write at p/p.go:15", got)
	}
}

// TestCloneStoresWriteThroughHelperFixture proves the strict rule follows a
// value from Get into the same-package functions and methods it is passed to,
// and into the methods called on it: a helper that writes it loses the write
// as surely as the caller would (the old detachNICs). A helper that only
// reads it, a value receiver, and a call into another object pass.
func TestCloneStoresWriteThroughHelperFixture(t *testing.T) {
	const src = `package p

import "github.com/stackshy/cloudemu/v2/internal/memstore"

type vm struct {
	state string
	nics  []string
}

type nicAttacher interface{ Detach(v *vm) }

type Mock struct {
	vms *memstore.Store[*vm]
	nic nicAttacher
}

func (m *Mock) Terminate(id string) {
	v, _ := m.vms.Get(id)
	m.detach(v) // want
	m.read(v)
	clearState(v) // want
	v.reset() // want
	_ = v.copyState()
	m.loop(v)
	m.setNIC(id, &v.nics) // want
	m.nic.Detach(v)
}

func (m *Mock) detach(inst *vm) { inst.nics = nil }

func (m *Mock) read(inst *vm) string { return inst.state }

func clearState(inst *vm) { setState(inst, "") }

func setState(inst *vm, s string) { inst.state = s }

func (v *vm) reset() { v.state = "" }

func (v vm) copyState() string { v.state = "x"; return v.state }

func (m *Mock) loop(inst *vm) {
	if inst.state == "" {
		m.loop(inst)
	}
}

func (m *Mock) setNIC(_ string, nics *[]string) { *nics = nil }
`

	fset := token.NewFileSet()

	f, err := parser.ParseFile(fset, "p/p.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}

	var want []string

	for i, line := range strings.Split(src, "\n") {
		if strings.HasSuffix(line, "// want") {
			want = append(want, "p/p.go:"+strconv.Itoa(i+1))
		}
	}

	var got []string
	for _, st := range cloneStoreWriteSites(newGoPkg(fset, "p", map[string]*ast.File{"p/p.go": f}), map[string]bool{"vm": true}) {
		got = append(got, st.pos)
	}

	if !slices.Equal(got, want) {
		t.Fatalf("sites = %v, want %v", got, want)
	}
}

// clonerTypes maps each package dir to the type names internal/clonegen
// lists for it.
func clonerTypes(t *testing.T, s *source) map[string]map[string]bool {
	t.Helper()

	b, err := s.read(cloneAllowlist)
	if err != nil {
		t.Fatal(err)
	}

	out := map[string]map[string]bool{}

	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		dot := strings.LastIndex(line, ".")
		if dot < 0 {
			continue
		}

		dir := strings.TrimPrefix(line[:dot], modulePath+"/")
		if out[dir] == nil {
			out[dir] = map[string]bool{}
		}

		out[dir][strings.TrimPrefix(line[dot+1:], "*")] = true
	}

	return out
}

// cloneStoreWriteSites returns the writes through Get on the pointer stores
// of p whose element type is in cloners, including the calls that hand the
// value to a same-package helper that writes it.
func cloneStoreWriteSites(p *goPkg, cloners map[string]bool) []site {
	if len(cloners) == 0 {
		return nil
	}

	return writeThroughGetSitesWhere(p, true, func(elem ast.Expr) bool {
		id, ok := elem.(*ast.StarExpr).X.(*ast.Ident)

		return ok && cloners[id.Name]
	})
}

// pointerStoresWhere returns, per struct type, the fields that are a
// memstore.Store of pointers whose element type (a *ast.StarExpr) keep
// accepts, and the union of those field names.
func pointerStoresWhere(p *goPkg, keep func(elem ast.Expr) bool) (map[string]map[string]bool, map[string]bool) {
	byType, anyType := map[string]map[string]bool{}, map[string]bool{}

	for name := range p.types {
		for _, f := range fields(p.structType(name)) {
			elem, ok := isMemstore(p.file(name), f.typ)
			if _, isPtr := elem.(*ast.StarExpr); !ok || !isPtr || !keep(elem) {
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
	return writeThroughGetSitesWhere(p, false, func(ast.Expr) bool { return true })
}

// writeThroughGetSitesWhere returns the writes through Get on the pointer
// stores whose element keep accepts. With helpers it also returns the calls
// that pass the value to a same-package helper that writes it.
func writeThroughGetSitesWhere(p *goPkg, helpers bool, keep func(elem ast.Expr) bool) []site {
	byType, anyType := pointerStoresWhere(p, keep)
	if len(anyType) == 0 {
		return nil
	}

	h := &helperScan{p: p, memo: map[paramRef]bool{}}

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

			bound := getBound(fn.Body, m)
			ws := boundWrites(fn.Body, bound)

			if helpers && len(bound) > 0 {
				ws = append(ws, h.calls(fn, bound)...)
				slices.SortFunc(ws, func(a, b ast.Node) int { return int(a.Pos() - b.Pos()) })
			}

			for _, w := range ws {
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

// getBound returns the variables of body bound from a pointer store's Get.
func getBound(body *ast.BlockStmt, m storeMatch) map[string]bool {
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

	return bound
}

// boundWrites returns the writes in body rooted at a variable of bound,
// other than rebinding it.
func boundWrites(body *ast.BlockStmt, bound map[string]bool) []ast.Node {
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

// paramRef is a parameter of a function, or its receiver (idx -1).
type paramRef struct {
	fn  *ast.FuncDecl
	idx int
}

// helperScan follows a value into the functions and methods of its package:
// a call writes the value when it passes it (or a part of it) to a parameter
// the callee writes through, directly or in turn through a helper, or calls a
// pointer-receiver method on it that writes its receiver. Calls on another
// object (m.engine.Stop(v)) or into another package are not followed.
type helperScan struct {
	p    *goPkg
	memo map[paramRef]bool
}

// calls returns the calls in caller's body that write a variable of bound
// through a helper.
func (h *helperScan) calls(caller *ast.FuncDecl, bound map[string]bool) []ast.Node {
	var out []ast.Node

	ast.Inspect(caller.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}

		if slices.ContainsFunc(h.callees(caller, call, bound), h.writes) {
			out = append(out, call)
		}

		return true
	})

	return out
}

// callees returns the parameters of same-package functions that call hands a
// variable of bound to.
func (h *helperScan) callees(caller *ast.FuncDecl, call *ast.CallExpr, bound map[string]bool) []paramRef {
	var (
		decls []*ast.FuncDecl
		out   []paramRef
	)

	switch f := call.Fun.(type) {
	case *ast.Ident:
		decls = append(decls, h.p.funcs[f.Name])
	case *ast.SelectorExpr:
		x, ok := f.X.(*ast.Ident)

		switch {
		case !ok:
		case bound[x.Name]:
			for _, byName := range h.p.methods {
				if d := byName[f.Sel.Name]; d != nil && isPointerRecv(d) {
					out = append(out, paramRef{fn: d, idx: -1})
				}
			}
		case x.Name == recvName(caller):
			decls = append(decls, h.p.methods[recvType(caller.Recv.List[0].Type)][f.Sel.Name])
		}
	}

	for _, d := range decls {
		for i, a := range call.Args {
			if base, _ := selectorChain(unaddr(a)); d != nil && bound[base] {
				out = append(out, paramRef{fn: d, idx: i})
			}
		}
	}

	return out
}

// writes reports whether ref's function writes through ref.
func (h *helperScan) writes(ref paramRef) bool {
	if got, ok := h.memo[ref]; ok {
		return got
	}

	h.memo[ref] = false // a recursive call adds nothing

	name := paramName(ref)
	if name == "" || name == "_" || ref.fn.Body == nil {
		return false
	}

	bound := map[string]bool{name: true}
	got := len(boundWrites(ref.fn.Body, bound)) > 0 || len(h.calls(ref.fn, bound)) > 0
	h.memo[ref] = got

	return got
}

// paramName is the name of ref's parameter or receiver; a variadic parameter
// takes every argument from its position on.
func paramName(ref paramRef) string {
	if ref.idx < 0 {
		return recvName(ref.fn)
	}

	var names []string

	for _, f := range ref.fn.Type.Params.List {
		for _, n := range f.Names {
			names = append(names, n.Name)
		}
	}

	switch {
	case ref.idx < len(names):
		return names[ref.idx]
	case len(names) > 0 && isVariadic(ref.fn):
		return names[len(names)-1]
	}

	return ""
}

func isVariadic(fn *ast.FuncDecl) bool {
	params := fn.Type.Params.List
	_, ok := params[len(params)-1].Type.(*ast.Ellipsis)

	return ok
}

func isPointerRecv(fn *ast.FuncDecl) bool {
	_, ok := fn.Recv.List[0].Type.(*ast.StarExpr)

	return ok
}

// unaddr strips a leading & from e.
func unaddr(e ast.Expr) ast.Expr {
	if u, ok := e.(*ast.UnaryExpr); ok && u.Op == token.AND {
		return u.X
	}

	return e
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
