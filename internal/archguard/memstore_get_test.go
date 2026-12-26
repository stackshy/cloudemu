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

// TestGuardNoWriteThroughGet keeps stored values behind the store's lock. A
// value a memstore.Store or memstore.Cell hands out is shared with every
// reader: the result of Get, All, Filter, SortedValues, Page and Cell.Load,
// the value parameter of an Any, Filter or Range* callback, and what a
// same-package function returns from one of those. Nothing writes through
// it: no assignment, ++, --, delete, clear, copy, maps.Copy, in-place sort or
// json.Unmarshal that reaches the stored object (a pointer store) or a map,
// slice or pointer inside it (a value store hands out a copy, so a plain
// field write is fine), and no call of a same-package function or method
// that writes the parameter or receiver it is handed. A variable bound from
// Get or Load is not read after an Update or Mutate of the same store in the
// same function: the edit went to a clone, so the variable is stale. Writes
// go through Update, UpdateOrDelete, Mutate or Cell.Mutate. Scope:
// providers/** and services/**. Lines are path:Func or path:Type.Method,
// allow lines only.
func TestGuardNoWriteThroughGet(t *testing.T) {
	s := repo(t)
	pkgs := s.packages(t, prodFiles(s.files, storageScope()))

	var sites []site
	for _, p := range pkgs {
		sites = append(sites, sharedWriteSites(p)...)
	}

	checkRatchetClasses(t, "memstore_get", sites, classAllow)
}

func TestNoWriteThroughGetFixtures(t *testing.T) {
	pkgFixtures(t, "memget", func(pkgs []*goPkg) []site {
		var out []site
		for _, p := range pkgs {
			out = append(out, sharedWriteSites(p)...)
		}

		return out
	})
}

// flowKind says how a value relates to the store it came from.
type flowKind int

const (
	kindPtr  flowKind = iota + 1 // points into the stored object: every write through it is shared
	kindVal                      // a copy: its maps, slices and pointers are still shared
	kindColl                     // a fresh map or slice of stored values (All, Filter, SortedValues, Page)
)

// binding is a value that came from a store.
type storeBinding struct {
	kind  flowKind
	elem  flowKind  // element kind of a kindColl
	texpr ast.Expr  // the value's type when known; for kindColl the element type
	store string    // the store a Get or Load read, for the stale-read rule
	at    token.Pos // where Get or Load bound it
}

// ref is what a name holds: a stored value, or a parameter of the function
// being summarised. A parameter is followed under two hypotheses: the caller
// hands it the stored object itself (hyp[0]) or a copy of it (hyp[1]).
type ref struct {
	shared *storeBinding
	param  int // parameter index, -1 for the receiver; valid when hyp is set
	hyp    [2]*storeBinding
}

func (r *ref) isParam() bool { return r != nil && (r.hyp[0] != nil || r.hyp[1] != nil) }

// event gives a name its value from pos on, inside scope. For a field path
// it says instead, per hypothesis, whether the field got a private new
// value.
type event struct {
	pos   token.Pos
	scope ast.Node
	r     *ref // nil: the name holds nothing shared from here on
	fresh [2]bool
}

// summary says what a function does with what it is handed and what it
// returns: for the receiver and each parameter, whether it writes through
// it when handed the stored object ([0]) or a copy ([1]); and which results
// are stored values.
type summary struct {
	recv    [2]bool
	params  [][2]bool
	results []*storeBinding
}

func (s *summary) equal(o *summary) bool {
	if o == nil || s.recv != o.recv || !slices.Equal(s.params, o.params) || len(s.results) != len(o.results) {
		return false
	}

	for i, b := range s.results {
		c := o.results[i]
		if (b == nil) != (c == nil) || b != nil && (b.kind != c.kind || b.elem != c.elem) {
			return false
		}
	}

	return true
}

// storeField is a memstore.Store or memstore.Cell field.
type storeField struct {
	cell bool
	elem ast.Expr // V of Store[V], T of Cell[T]
}

// storeIndex lists the store and cell fields of a package by struct type,
// and by field name over all types.
type storeIndex struct {
	byType map[string]map[string]storeField
	stores map[string]storeField
	cells  map[string]storeField
}

func indexStores(p *goPkg) storeIndex {
	idx := storeIndex{byType: map[string]map[string]storeField{}, stores: map[string]storeField{}, cells: map[string]storeField{}}

	for _, name := range slices.Sorted(maps.Keys(p.types)) {
		for _, f := range fields(p.structType(name)) {
			kind, elem, ok := memstoreType(p.file(name), f.typ)
			if !ok {
				continue
			}

			sf := storeField{cell: kind == "Cell", elem: elem}
			if idx.byType[name] == nil {
				idx.byType[name] = map[string]storeField{}
			}

			idx.byType[name][f.name] = sf

			byName := idx.stores
			if sf.cell {
				byName = idx.cells
			}

			// A name shared by a pointer store and a value store resolves to
			// the pointer store, the stricter of the two.
			if old, seen := byName[f.name]; !seen || !isStar(old.elem) {
				byName[f.name] = sf
			}
		}
	}

	return idx
}

// memstoreType reports whether e is memstore.Store[V] or memstore.Cell[T],
// or a pointer to one, in file f, and returns "Store" or "Cell" and the
// element type.
func memstoreType(f *ast.File, e ast.Expr) (string, ast.Expr, bool) {
	x, ok := derefType(e).(*ast.IndexExpr)
	if !ok {
		return "", nil, false
	}

	sel, ok := isPkgSel(x.X, importName(f, modulePath+"/internal/memstore"))
	if !ok || sel != "Store" && sel != "Cell" {
		return "", nil, false
	}

	return sel, x.Index, true
}

func isStar(e ast.Expr) bool {
	_, ok := e.(*ast.StarExpr)

	return ok
}

// pkgFlow is the write analysis of one package: its stores and the summary
// of every function, grown until nothing changes. Summaries stay inside the
// package.
type pkgFlow struct {
	p      *goPkg
	stores storeIndex
	sums   map[*ast.FuncDecl]*summary
}

// maxSummaryRounds bounds the same-package fixpoint. Each round only adds
// facts, so it settles long before.
const maxSummaryRounds = 32

func sharedWriteSites(p *goPkg) []site {
	pf := &pkgFlow{p: p, stores: indexStores(p), sums: map[*ast.FuncDecl]*summary{}}
	if len(pf.stores.byType) == 0 {
		return nil
	}

	var decls []*ast.FuncDecl

	for _, rel := range slices.Sorted(maps.Keys(p.files)) {
		for _, d := range p.files[rel].Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Body != nil {
				decls = append(decls, fn)
			}
		}
	}

	for range maxSummaryRounds {
		changed := false

		for _, fn := range decls {
			if sum := pf.scan(fn).sum; !sum.equal(pf.sums[fn]) {
				pf.sums[fn], changed = sum, true
			}
		}

		if !changed {
			break
		}
	}

	var out []site

	for _, fn := range decls {
		for _, n := range pf.scan(fn).hits {
			out = append(out, site{key: declKey(p.declFile[fn], fn), pos: p.pos(n)})
		}
	}

	return out
}

// mutation is an Update, UpdateOrDelete or Mutate call on a store.
type mutation struct {
	store    string
	pos, end token.Pos
}

// funcScan walks one function in source order.
type funcScan struct {
	pf     *pkgFlow
	file   *ast.File
	events map[string][]event
	fields map[string][]event // field paths given a new value, keyed name.f.g
	muts   []mutation
	cbLits map[*ast.FuncLit]bool
	lits   int // function literals around the current node
	sum    *summary
	hits   []ast.Node
}

func (pf *pkgFlow) scan(fn *ast.FuncDecl) *funcScan {
	w := &funcScan{pf: pf, file: pf.p.files[pf.p.declFile[fn]], events: map[string][]event{}, fields: map[string][]event{}, cbLits: map[*ast.FuncLit]bool{},
		sum: &summary{params: make([][2]bool, len(storeParamNames(fn.Type)))}}

	if fn.Type.Results != nil {
		w.sum.results = make([]*storeBinding, fn.Type.Results.NumFields())
	}

	if fn.Recv != nil && len(fn.Recv.List) > 0 {
		w.bindParam(recvName(fn), -1, fn.Recv.List[0].Type, fn.Body)
	}

	for i, pn := range storeParamNames(fn.Type) {
		w.bindParam(pn.name, i, pn.typ, fn.Body)
	}

	var stack []ast.Node

	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if n == nil {
			if _, ok := stack[len(stack)-1].(*ast.FuncLit); ok {
				w.lits--
			}

			stack = stack[:len(stack)-1]

			return true
		}

		var parent ast.Node
		if len(stack) > 0 {
			parent = stack[len(stack)-1]
		}

		w.visit(n, parent)

		if _, ok := n.(*ast.FuncLit); ok {
			w.lits++
		}

		stack = append(stack, n)

		return true
	})

	return w
}

type paramName struct {
	name string
	typ  ast.Expr
}

// storeParamNames flattens a parameter list; an unnamed parameter has name "".
func storeParamNames(ft *ast.FuncType) []paramName {
	var out []paramName

	for _, f := range ft.Params.List {
		if len(f.Names) == 0 {
			out = append(out, paramName{typ: f.Type})

			continue
		}

		for _, n := range f.Names {
			out = append(out, paramName{name: n.Name, typ: f.Type})
		}
	}

	return out
}

// bindParam binds a parameter or receiver. Only a pointer or an interface
// can hold the stored object itself; any other type gets a copy.
func (w *funcScan) bindParam(name string, i int, typ ast.Expr, body *ast.BlockStmt) {
	if ell, ok := typ.(*ast.Ellipsis); ok {
		typ = &ast.ArrayType{Elt: ell.Elt}
	}

	r := &ref{param: i, hyp: [2]*storeBinding{nil, {kind: kindVal, texpr: deref1(typ)}}}

	switch u := w.underlying(typ).(type) {
	case *ast.StarExpr, *ast.InterfaceType:
		r.hyp[0] = &storeBinding{kind: kindPtr, texpr: typ}
	case *ast.Ident:
		if u.Name == "any" {
			r.hyp[0] = &storeBinding{kind: kindPtr, texpr: typ}
		}
	}

	w.bind(name, body.Pos(), body, r)
}

func (w *funcScan) visit(n, parent ast.Node) {
	switch n := n.(type) {
	case *ast.AssignStmt:
		w.assign(n, parent)
	case *ast.DeclStmt:
		w.declare(n, parent)
	case *ast.RangeStmt:
		w.rangeBind(n)
	case *ast.FuncLit:
		if !w.cbLits[n] {
			for _, pn := range storeParamNames(n.Type) {
				w.bind(pn.name, n.Body.Pos(), n, nil)
			}
		}
	case *ast.IncDecStmt:
		w.write(n, n.X, false)
	case *ast.CallExpr:
		w.call(n)
	case *ast.ReturnStmt:
		w.returns(n)
	case *ast.Ident:
		w.read(n, parent)
	}
}

func (w *funcScan) bind(name string, pos token.Pos, scope ast.Node, r *ref) {
	if name != "" && name != "_" && scope != nil {
		w.events[name] = append(w.events[name], event{pos: pos, scope: scope, r: r})
	}
}

// resolve returns what name holds at pos: the latest event before pos whose
// scope contains pos. A plain assignment inside a block holds to the end of
// that block, so after an if that rebinds a Get result in one branch the
// name still counts as the stored value.
func (w *funcScan) resolve(name string, pos token.Pos) *ref {
	if e := latest(w.events[name], pos); e != nil {
		return e.r
	}

	return nil
}

// latest returns the last of events before pos whose scope contains pos.
func latest(events []event, pos token.Pos) *event {
	var best *event

	for i, e := range events {
		if e.pos <= pos && e.scope.Pos() <= pos && pos < e.scope.End() && (best == nil || e.pos >= best.pos) {
			best = &events[i]
		}
	}

	return best
}

// freshField reports whether a write to name.ops goes into a field of a
// private copy that an earlier assignment in scope gave a new value (out :=
// *s; out.Tags = map[string]string{}; out.Tags[k] = v), so it writes nothing
// shared. Only field prefixes count.
func (w *funcScan) freshField(name string, ops []pathOp, pos token.Pos, h int) bool {
	root := latest(w.events[name], pos)
	if root == nil {
		return false
	}

	for k := 1; k < len(ops) && ops[k-1].kind == opSel; k++ {
		if e := latest(w.fields[fieldKey(name, ops[:k])], pos); e != nil && e.pos > root.pos && e.fresh[h] {
			return true
		}
	}

	return false
}

// fieldKey renders name.f.g for a path of field selections.
func fieldKey(name string, ops []pathOp) string {
	for _, op := range ops {
		name += "." + op.name
	}

	return name
}

// assignField records that a field path of a tracked name got a new value.
// The field is fresh when the place is private and the value does not come
// from a store; a later write that is not fresh ends an earlier fresh one.
func (w *funcScan) assignField(lhs, rhs ast.Expr, parent ast.Node, at token.Pos) {
	name, ops, addr, ok := pathOf(lhs)
	if !ok || addr || len(ops) == 0 || slices.ContainsFunc(ops, func(op pathOp) bool { return op.kind != opSel }) {
		return
	}

	r := w.resolve(name, lhs.Pos())
	if r == nil || parent == nil {
		return
	}

	newValue := w.classify([]ast.Expr{rhs}, 0, 1) == nil

	var fresh [2]bool

	if r.isParam() {
		for h, b := range r.hyp {
			fresh[h] = newValue && b != nil && !w.sharedWrite(b, ops, false)
		}
	} else {
		fresh[0] = newValue && !w.sharedWrite(r.shared, ops, false)
		fresh[1] = fresh[0]
	}

	key := fieldKey(name, ops)
	w.fields[key] = append(w.fields[key], event{pos: at, scope: parent, fresh: fresh})
}

func (w *funcScan) assign(as *ast.AssignStmt, parent ast.Node) {
	if as.Tok != token.DEFINE {
		for i, lhs := range as.Lhs {
			if _, bare := lhs.(*ast.Ident); bare {
				continue
			}

			w.write(as, lhs, false)

			if as.Tok == token.ASSIGN && len(as.Lhs) == len(as.Rhs) {
				w.assignField(lhs, as.Rhs[i], parent, as.End())
			}
		}
	}

	if as.Tok != token.DEFINE && as.Tok != token.ASSIGN {
		return
	}

	for i, lhs := range as.Lhs {
		if id, ok := lhs.(*ast.Ident); ok {
			w.bind(id.Name, as.End(), parent, w.classify(as.Rhs, i, len(as.Lhs)))
		}
	}
}

func (w *funcScan) declare(d *ast.DeclStmt, parent ast.Node) {
	gd, ok := d.Decl.(*ast.GenDecl)
	if !ok || gd.Tok != token.VAR {
		return
	}

	for _, spec := range gd.Specs {
		vs, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}

		for i, id := range vs.Names {
			var r *ref
			if len(vs.Values) > 0 {
				r = w.classify(vs.Values, i, len(vs.Names))
			}

			w.bind(id.Name, d.End(), parent, r)
		}
	}
}

func (w *funcScan) rangeBind(rs *ast.RangeStmt) {
	var r *ref
	if call, ok := unparen(rs.X).(*ast.CallExpr); ok {
		r = w.callResult(call, 0)
	} else {
		r = w.derived(rs.X)
	}

	if k, ok := rs.Key.(*ast.Ident); ok {
		w.bind(k.Name, rs.Body.Pos(), rs, nil)
	}

	if v, ok := rs.Value.(*ast.Ident); ok {
		w.bind(v.Name, rs.Body.Pos(), rs, w.element(r))
	}
}

// element is what ranging over r yields as the value.
func (w *funcScan) element(r *ref) *ref {
	switch {
	case r == nil:
		return nil
	case r.isParam():
		out := &ref{param: r.param, hyp: [2]*storeBinding{w.elementOf(r.hyp[0]), w.elementOf(r.hyp[1])}}
		if out.isParam() {
			return out
		}
	default:
		if b := w.elementOf(r.shared); b != nil {
			return &ref{shared: b}
		}
	}

	return nil
}

func (w *funcScan) elementOf(b *storeBinding) *storeBinding {
	switch {
	case b == nil:
		return nil
	case b.kind == kindColl:
		return &storeBinding{kind: b.elem, texpr: b.texpr}
	}

	return w.deriveB(b, []pathOp{{kind: opIndex}}, false)
}

// classify returns what the i-th of n names assigned from rhs holds.
func (w *funcScan) classify(rhs []ast.Expr, i, n int) *ref {
	if len(rhs) == 1 && n > 1 {
		switch e := unparen(rhs[0]).(type) {
		case *ast.CallExpr:
			return w.callResult(e, i)
		case *ast.IndexExpr:
			if i == 0 {
				return w.derived(e)
			}
		}

		return nil
	}

	if i >= len(rhs) {
		return nil
	}

	if call, ok := unparen(rhs[i]).(*ast.CallExpr); ok {
		return w.callResult(call, 0)
	}

	return w.derived(rhs[i])
}

func unparen(e ast.Expr) ast.Expr {
	for {
		p, ok := e.(*ast.ParenExpr)
		if !ok {
			return e
		}

		e = p.X
	}
}

// storeCall matches <owner>.<field>.<method>(...) on a store field (cell
// false) or a cell field (cell true), and returns the field, a key naming
// the store and the method. Through an owner of a known same-package type
// only that type's fields count; through anything else, any store field of
// the package with that name.
func (w *funcScan) storeCall(c *ast.CallExpr, cell bool) (storeField, string, string, bool) {
	m, ok := c.Fun.(*ast.SelectorExpr)
	if !ok {
		return storeField{}, "", "", false
	}

	field, ok := m.X.(*ast.SelectorExpr)
	if !ok {
		return storeField{}, "", "", false
	}

	if typ := w.localType(field.X); typ != "" && w.pf.p.structType(typ) != nil {
		sf, ok := w.pf.stores.byType[typ][field.Sel.Name]

		return sf, exprKey(field), m.Sel.Name, ok && sf.cell == cell
	}

	byName := w.pf.stores.stores
	if cell {
		byName = w.pf.stores.cells
	}

	sf, ok := byName[field.Sel.Name]

	return sf, exprKey(field), m.Sel.Name, ok
}

// sourceKind says what a store method hands out as its first result.
func sourceKind(method string, cell bool) flowKind {
	switch {
	case cell && method == "Load", !cell && method == "Get":
		return kindVal
	case !cell && (method == "All" || method == "Filter" || method == "SortedValues" || method == "Page"):
		return kindColl
	}

	return 0
}

func isMutator(method string, cell bool) bool {
	return method == "Mutate" || !cell && (method == "Update" || method == "UpdateOrDelete")
}

func isCallbackSource(method string) bool {
	switch method {
	case "Any", "Filter", "RangeFrom", "RangeBefore", "RangeViewFrom", "RangeViewBefore":
		return true
	}

	return false
}

// storedValue is the binding of one value of store sf.
func storedValue(sf storeField) *storeBinding {
	if isStar(sf.elem) {
		return &storeBinding{kind: kindPtr, texpr: sf.elem}
	}

	return &storeBinding{kind: kindVal, texpr: sf.elem}
}

// callResult returns what the i-th result of call holds. append's result
// shares its first argument's backing array.
func (w *funcScan) callResult(call *ast.CallExpr, i int) *ref {
	if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "append" && len(call.Args) > 0 && i == 0 {
		return w.derived(call.Args[0])
	}

	for _, cell := range []bool{false, true} {
		sf, key, method, ok := w.storeCall(call, cell)
		if !ok {
			continue
		}

		switch sourceKind(method, cell) {
		case kindVal:
			if i == 0 {
				b := storedValue(sf)
				b.store, b.at = key, call.End()

				return &ref{shared: b}
			}
		case kindColl:
			if i == 0 {
				return &ref{shared: &storeBinding{kind: kindColl, elem: storedValue(sf).kind, texpr: sf.elem}}
			}
		}

		return nil
	}

	if fn, _ := w.calleeOf(call.Fun); fn != nil {
		if sum := w.pf.sums[fn]; sum != nil && i < len(sum.results) && sum.results[i] != nil {
			b := *sum.results[i]

			return &ref{shared: &b}
		}
	}

	return nil
}

type opKind int

const (
	opSel opKind = iota
	opIndex
	opStar
	opSlice
)

type pathOp struct {
	kind opKind
	name string
}

// pathOf unwinds an expression to its base name and the steps from it, in
// order: a.b[k].c is a with [.b, [k], .c]. A leading & is reported as addr.
func pathOf(e ast.Expr) (name string, ops []pathOp, addr, ok bool) {
	e = unparen(e)
	if u, isAddr := e.(*ast.UnaryExpr); isAddr && u.Op == token.AND {
		e, addr = u.X, true
	}

	for {
		switch x := e.(type) {
		case *ast.Ident:
			slices.Reverse(ops)

			return x.Name, ops, addr, true
		case *ast.SelectorExpr:
			ops, e = append(ops, pathOp{kind: opSel, name: x.Sel.Name}), x.X
		case *ast.IndexExpr:
			ops, e = append(ops, pathOp{kind: opIndex}), x.X
		case *ast.SliceExpr:
			ops, e = append(ops, pathOp{kind: opSlice}), x.X
		case *ast.StarExpr:
			ops, e = append(ops, pathOp{kind: opStar}), x.X
		case *ast.ParenExpr:
			e = x.X
		default:
			return "", nil, false, false
		}
	}
}

// derived returns what e holds when it is a path from a tracked name.
func (w *funcScan) derived(e ast.Expr) *ref {
	name, ops, addr, ok := pathOf(e)
	if !ok {
		return nil
	}

	r := w.resolve(name, e.Pos())

	switch {
	case r == nil:
		return nil
	case r.isParam():
		out := &ref{param: r.param, hyp: [2]*storeBinding{w.deriveB(r.hyp[0], ops, addr), w.deriveB(r.hyp[1], ops, addr)}}
		if out.isParam() {
			return out
		}
	default:
		if b := w.deriveB(r.shared, ops, addr); b != nil {
			return &ref{shared: b}
		}
	}

	return nil
}

// deriveB returns the binding of the value ops reach from b, or of its
// address when addr is set.
func (w *funcScan) deriveB(b *storeBinding, ops []pathOp, addr bool) *storeBinding {
	if b == nil || len(ops) == 0 && !addr {
		return b
	}

	if b.kind == kindColl {
		switch {
		case len(ops) == 0:
			return b
		case ops[0].kind == opIndex:
			return w.deriveB(&storeBinding{kind: b.elem, texpr: b.texpr}, ops[1:], addr)
		case ops[0].kind == opSlice:
			return w.deriveB(b, ops[1:], addr)
		}

		return nil
	}

	shared, t := w.reach(b, ops)

	switch {
	case addr && shared:
		return &storeBinding{kind: kindPtr, texpr: &ast.StarExpr{X: t}}
	case addr:
		return &storeBinding{kind: kindVal, texpr: t}
	case isStar(w.underlying(t)):
		return &storeBinding{kind: kindPtr, texpr: t}
	}

	return &storeBinding{kind: kindVal, texpr: t}
}

// reach walks ops from b and reports whether the place they name is shared
// with the store, and its type when known. The pointer a kindPtr value
// holds is the stored object. The top of a kindVal value is a private copy:
// only a map, a slice or a pointer below it leads into shared memory. A step
// through an unknown type counts as shared when it indexes or dereferences.
func (w *funcScan) reach(b *storeBinding, ops []pathOp) (bool, ast.Expr) {
	shared, t := b.kind == kindPtr, b.texpr
	if shared {
		t = deref1(t)
	}

	for _, op := range ops {
		u := w.underlying(t)

		switch op.kind {
		case opSel:
			if s, ok := u.(*ast.StarExpr); ok {
				shared, u = true, w.underlying(s.X)
			}

			t = fieldType(u, op.name)
		case opIndex:
			switch x := u.(type) {
			case *ast.MapType:
				shared, t = true, x.Value
			case *ast.ArrayType:
				shared, t = shared || x.Len == nil, x.Elt
			default:
				shared, t = true, nil
			}
		case opStar:
			shared, t = true, deref1(t)
		case opSlice:
			if a, ok := u.(*ast.ArrayType); !ok || a.Len == nil {
				shared = true
			}
		}
	}

	return shared, t
}

func deref1(e ast.Expr) ast.Expr {
	if s, ok := e.(*ast.StarExpr); ok {
		return s.X
	}

	return e
}

// underlying resolves a same-package named type to its definition.
func (w *funcScan) underlying(t ast.Expr) ast.Expr {
	const maxHops = 8

	for range maxHops {
		id, ok := unparen(t).(*ast.Ident)
		if !ok {
			return unparen(t)
		}

		ts := w.pf.p.types[id.Name]
		if ts == nil {
			return id
		}

		t = ts.Type
	}

	return t
}

// fieldType returns the type of field name of a struct type, or nil.
func fieldType(t ast.Expr, name string) ast.Expr {
	st, ok := t.(*ast.StructType)
	if !ok {
		return nil
	}

	for _, f := range fields(st) {
		if f.name == name {
			return f.typ
		}
	}

	return nil
}

// localType names the same-package type of e, or "".
func (w *funcScan) localType(e ast.Expr) string {
	name, ops, _, ok := pathOf(e)
	if !ok {
		return ""
	}

	var b *storeBinding

	switch r := w.resolve(name, e.Pos()); {
	case r.isParam():
		b = r.hyp[0]
	case r != nil:
		b = r.shared
	}

	if b == nil || b.kind == kindColl {
		return ""
	}

	_, t := w.reach(&storeBinding{kind: kindVal, texpr: deref1(b.texpr)}, ops)
	if id, ok := deref1(t).(*ast.Ident); ok && w.pf.p.types[id.Name] != nil {
		return id.Name
	}

	return ""
}

// write checks one written expression. ref is set for a call that writes
// into the map, slice or pointer target holds (delete, clear, copy,
// maps.Copy, an in-place sort, json.Unmarshal).
func (w *funcScan) write(n ast.Node, target ast.Expr, ref bool) {
	name, ops, _, ok := pathOf(target)
	if !ok {
		return
	}

	pos := target.Pos()

	switch r := w.resolve(name, pos); {
	case r.isParam():
		for h, b := range r.hyp {
			if b != nil && !w.freshField(name, ops, pos, h) && w.sharedWrite(b, ops, ref) {
				w.markParam(r.param, h)
			}
		}
	case r != nil && !w.freshField(name, ops, pos, 0) && w.sharedWrite(r.shared, ops, ref):
		w.hits = append(w.hits, n)
	}
}

func (w *funcScan) sharedWrite(b *storeBinding, ops []pathOp, ref bool) bool {
	if b.kind == kindColl {
		switch {
		case len(ops) == 0:
			return false
		case ops[0].kind == opIndex:
			return w.sharedWrite(&storeBinding{kind: b.elem, texpr: b.texpr}, ops[1:], ref)
		case ops[0].kind == opSlice:
			return w.sharedWrite(b, ops[1:], ref)
		}

		return false
	}

	if len(ops) == 0 && !ref {
		return false // the variable itself gets a new value
	}

	shared, t := w.reach(b, ops)
	if shared || !ref {
		return shared
	}

	switch u := w.underlying(t).(type) {
	case *ast.StructType, *ast.FuncType, *ast.ChanType, *ast.InterfaceType:
		return false
	case *ast.ArrayType:
		return u.Len == nil
	case *ast.Ident:
		return !isBuiltinType(u.Name)
	}

	return true // a map, a pointer, or a type from another package
}

func isBuiltinType(name string) bool {
	switch name {
	case "string", "bool", "byte", "rune", "error", "any", "int", "int8", "int16", "int32", "int64",
		"uint", "uint8", "uint16", "uint32", "uint64", "uintptr", "float32", "float64", "complex64", "complex128":
		return true
	}

	return false
}

func (w *funcScan) markParam(param, h int) {
	if param < 0 {
		w.sum.recv[h] = true
	} else if param < len(w.sum.params) {
		w.sum.params[param][h] = true
	}
}

func (w *funcScan) call(c *ast.CallExpr) {
	w.storeEffects(c)

	if i, ok := w.refWriter(c); ok && i < len(c.Args) {
		target := c.Args[i]
		if u, isAddr := target.(*ast.UnaryExpr); isAddr && u.Op == token.AND {
			target = u.X
		}

		w.write(c, target, true)
	}

	fn, recv := w.calleeOf(c.Fun)
	if fn == nil || w.pf.sums[fn] == nil {
		return
	}

	sum := w.pf.sums[fn]

	if recv != nil {
		w.passes(c, recv, sum.recv, !isStar(fn.Recv.List[0].Type))
	}

	for i, a := range c.Args {
		if pi := min(i, len(sum.params)-1); pi >= 0 {
			w.passes(c, a, sum.params[pi], false)
		}
	}
}

// storeEffects records a mutation for the stale-read rule and binds the
// value parameter of a store callback.
func (w *funcScan) storeEffects(c *ast.CallExpr) {
	for _, cell := range []bool{false, true} {
		sf, key, method, ok := w.storeCall(c, cell)
		if !ok {
			continue
		}

		if isMutator(method, cell) {
			w.muts = append(w.muts, mutation{store: key, pos: c.Pos(), end: c.End()})
		}

		if !cell && isCallbackSource(method) && len(c.Args) > 0 {
			w.callback(c, c.Args[len(c.Args)-1], storedValue(sf))
		}

		return
	}
}

// callback binds the value parameter of a store callback: a function
// literal's second parameter, or the summary of a named function.
func (w *funcScan) callback(c *ast.CallExpr, arg ast.Expr, v *storeBinding) {
	if lit, ok := arg.(*ast.FuncLit); ok {
		w.cbLits[lit] = true

		for i, pn := range storeParamNames(lit.Type) {
			var r *ref
			if i == 1 {
				r = &ref{shared: v}
			}

			w.bind(pn.name, lit.Body.Pos(), lit, r)
		}

		return
	}

	fn, _ := w.calleeOf(arg)
	if fn == nil || w.pf.sums[fn] == nil || len(w.pf.sums[fn].params) < 2 {
		return
	}

	h := 0
	if v.kind == kindVal {
		h = 1
	}

	if w.pf.sums[fn].params[1][h] {
		w.hits = append(w.hits, c)
	}
}

// passes checks handing a to a parameter whose summary is bits. A value
// receiver gets a copy.
func (w *funcScan) passes(c *ast.CallExpr, a ast.Expr, bits [2]bool, copied bool) {
	r := w.derived(a)
	if r == nil {
		return
	}

	hypOf := func(b *storeBinding) (int, bool) {
		switch {
		case b == nil || b.kind == kindColl:
			return 0, false
		case b.kind == kindPtr && !copied:
			return 0, true
		}

		return 1, true
	}

	if r.isParam() {
		for h, b := range r.hyp {
			if k, ok := hypOf(b); ok && bits[k] {
				w.markParam(r.param, h)
			}
		}

		return
	}

	if k, ok := hypOf(r.shared); ok && bits[k] {
		w.hits = append(w.hits, c)
	}
}

// refWriter returns the argument a call writes into: the builtins delete,
// clear and copy, maps.Copy and maps.DeleteFunc, the in-place slices and
// sort functions, and json.Unmarshal's target.
func (w *funcScan) refWriter(c *ast.CallExpr) (int, bool) {
	if id, ok := c.Fun.(*ast.Ident); ok {
		return 0, id.Name == "delete" || id.Name == "clear" || id.Name == "copy"
	}

	writers := map[string][]string{
		"maps":          {"Copy", "DeleteFunc"},
		"slices":        {"Sort", "SortFunc", "SortStableFunc", "Reverse", "Delete", "DeleteFunc", "Compact", "CompactFunc", "Replace"},
		"sort":          {"Strings", "Ints", "Float64s", "Slice", "SliceStable", "Sort", "Stable"},
		"encoding/json": {"Unmarshal"},
	}

	for path, names := range writers {
		if name, ok := isPkgSel(c.Fun, importName(w.file, path)); ok && slices.Contains(names, name) {
			if path == "encoding/json" {
				return 1, true
			}

			return 0, true
		}
	}

	return 0, false
}

// calleeOf resolves fun, the function of a call or a function value, to a
// same-package function or method, and returns the receiver expression of a
// method.
func (w *funcScan) calleeOf(fun ast.Expr) (*ast.FuncDecl, ast.Expr) {
	switch f := unparen(fun).(type) {
	case *ast.Ident:
		return w.pf.p.funcs[f.Name], nil
	case *ast.SelectorExpr:
		if typ := w.localType(f.X); typ != "" {
			return w.pf.p.methods[typ][f.Sel.Name], f.X
		}
	}

	return nil, nil
}

func (w *funcScan) returns(rs *ast.ReturnStmt) {
	if w.lits > 0 {
		return
	}

	for i := range w.sum.results {
		var r *ref

		switch {
		case len(rs.Results) == len(w.sum.results):
			r = w.classify(rs.Results, i, len(rs.Results))
		case len(rs.Results) == 1:
			if call, ok := unparen(rs.Results[0]).(*ast.CallExpr); ok {
				r = w.callResult(call, i)
			}
		}

		if r != nil && r.shared != nil && (w.sum.results[i] == nil || r.shared.kind == kindPtr) {
			w.sum.results[i] = &storeBinding{kind: r.shared.kind, elem: r.shared.elem, texpr: r.shared.texpr}
		}
	}
}

// read applies the stale-read rule to one use of a name.
func (w *funcScan) read(id *ast.Ident, parent ast.Node) {
	if len(w.muts) == 0 || !isRead(id, parent) {
		return
	}

	r := w.resolve(id.Name, id.Pos())
	if r == nil || r.shared == nil || r.shared.store == "" {
		return
	}

	for _, m := range w.muts {
		if m.store == r.shared.store && m.pos > r.shared.at && m.end <= id.Pos() {
			w.hits = append(w.hits, id)

			return
		}
	}
}

// isRead reports whether an identifier reads a variable: not a selected
// field name, a composite literal key, the target of a plain assignment or
// a declared name.
func isRead(id *ast.Ident, parent ast.Node) bool {
	switch p := parent.(type) {
	case *ast.SelectorExpr:
		return p.Sel != id
	case *ast.KeyValueExpr:
		return p.Key != id
	case *ast.AssignStmt:
		return p.Tok != token.ASSIGN && p.Tok != token.DEFINE || !slices.Contains(p.Lhs, ast.Expr(id))
	case *ast.RangeStmt:
		return p.Key != id && p.Value != id
	case *ast.Field, *ast.ValueSpec:
		return false
	}

	return true
}

// exprKey renders a store expression such as m.buckets or b.objects.
func exprKey(e ast.Expr) string {
	switch x := unparen(e).(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return exprKey(x.X) + "." + x.Sel.Name
	case *ast.IndexExpr:
		return exprKey(x.X) + "[" + exprKey(x.Index) + "]"
	case *ast.StarExpr:
		return "*" + exprKey(x.X)
	case *ast.BasicLit:
		return x.Value
	}

	return "?"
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

	return writeThroughGetSitesWhere(p, func(elem ast.Expr) bool {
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

// writeThroughGetSitesWhere returns the writes through Get on the pointer
// stores whose element keep accepts, and the calls that pass the value to a
// same-package helper that writes it.
func writeThroughGetSitesWhere(p *goPkg, keep func(elem ast.Expr) bool) []site {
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

			if len(bound) > 0 {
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

	name := refParamName(ref)
	if name == "" || name == "_" || ref.fn.Body == nil {
		return false
	}

	bound := map[string]bool{name: true}
	got := len(boundWrites(ref.fn.Body, bound)) > 0 || len(h.calls(ref.fn, bound)) > 0
	h.memo[ref] = got

	return got
}

// refParamName is the name of ref's parameter or receiver; a variadic parameter
// takes every argument from its position on.
func refParamName(ref paramRef) string {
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
