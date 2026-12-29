package archguard

import (
	"go/ast"
	"maps"
	"slices"
	"strings"
	"testing"
)

const (
	memstorePath    = modulePath + "/internal/memstore"
	itemindexPath   = modulePath + "/internal/itemindex"
	metricStorePath = modulePath + "/internal/monitoring/metricstore"
)

// TestGuardVersionedHoldsOnlyTrackedState keeps a save from skipping a service
// that changed. A type with Snapshot, Restore and Generation (snapshot.Versioned)
// saves nothing but memstore stores and cells built with the counter Generation
// reads, metric stores Generation adds, and scalars no method writes. Its
// stores are never replaced after New and Restore, a stored value has no lock
// or atomic of its own and is not written after it was handed to its store,
// and the Snapshot call graph asks neither the clock nor another service.
func TestGuardVersionedHoldsOnlyTrackedState(t *testing.T) {
	s := repo(t)
	kinds := moduleTypeKinds(t, s)
	checked := 0

	for _, p := range s.packages(t, prodFiles(s.files, []string{"providers/"})) {
		for _, root := range versionedTypes(p) {
			checked++

			for _, st := range versionedSites(p, kinds, root) {
				t.Errorf("%s: %s", st.pos, st.key)
			}
		}
	}

	if checked == 0 {
		t.Fatal("found no type with Snapshot, Restore and Generation")
	}

	t.Logf("%d versioned services", checked)
}

func TestVersionedStateFixtures(t *testing.T) {
	kinds := moduleTypeKinds(t, repo(t))

	pkgFixtures(t, "versioned", func(pkgs []*goPkg) []site {
		var out []site

		for _, p := range pkgs {
			for _, root := range versionedTypes(p) {
				out = append(out, versionedSites(p, kinds, root)...)
			}
		}

		return out
	})
}

func versionedTypes(p *goPkg) []string {
	var out []string

	for _, name := range slices.Sorted(maps.Keys(p.methods)) {
		ms := p.methods[name]
		if ms["Snapshot"] != nil && ms["Restore"] != nil && ms["Generation"] != nil && p.structType(name) != nil {
			out = append(out, name)
		}
	}

	return out
}

func versionedSites(p *goPkg, kinds map[string]map[string]string, root string) []site {
	snap := p.methods[root]["Snapshot"]
	v := &versioned{
		coverage: coverage{p: p, kinds: kinds, read: snapshotReads(p, snap), seen: map[string]bool{root: true}},
		root:     root,
		saved:    snapshotCalls(p, snap),
		install:  installOnly(p, root),
	}

	v.fields(root)
	v.generation()
	v.outside()
	v.uncounted()
	v.writtenAfterSet()

	return v.out
}

// versioned checks one type with a Generation method.
type versioned struct {
	coverage

	root    string
	saved   map[*ast.FuncDecl]bool // the Snapshot call graph
	install map[*ast.FuncDecl]bool // what only builds or restores the service
	metrics []string               // the fields that are metric stores
}

func (v *versioned) add(f field, typ, why string) {
	v.addAt(f.node, typ+"."+f.name+": "+why)
}

func (v *versioned) addAt(n ast.Node, what string) {
	v.out = append(v.out, site{key: v.p.dir + "." + what, pos: v.p.pos(n)})
}

// generation checks that Generation reads the counter and every metric store.
func (v *versioned) generation() {
	fn := v.p.methods[v.root]["Generation"]
	want := []string{}

	for _, fl := range fields(v.p.structType(v.root)) {
		if name, ok := isPkgSel(derefType(fl.typ), importName(v.p.file(v.root), memstorePath)); ok && name == "Counter" {
			want = append(want, fl.name+".Load")
		}
	}

	if len(want) != 1 {
		v.addAt(fn, v.root+" needs one memstore.Counter")
	}

	for _, name := range v.metrics {
		want = append(want, name+".Generation")
	}

	calls := map[string]bool{}

	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			_, names := selectorChain(sel)
			calls[strings.Join(names, ".")] = true
		}

		return true
	})

	for _, call := range want {
		if !calls[call] {
			v.addAt(fn, v.root+".Generation leaves out "+call)
		}
	}
}

// outside looks for what the saved state takes from outside the service: the
// time, and calls of the interfaces and functions it holds.
func (v *versioned) outside() {
	wiring := map[string]bool{}
	state := map[string]bool{}

	for _, fl := range v.stateFields(v.root) {
		state[fl.name] = true
	}

	for _, fl := range fields(v.p.structType(v.root)) {
		if k := syncKind(v.p.file(v.root), fl.typ); !state[fl.name] && k != "mutex" && k != "rwmutex" {
			wiring[fl.name] = true
		}
	}

	for _, fn := range allFuncs(v.p) {
		if !v.saved[fn] {
			continue
		}

		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.SelectorExpr:
				if n.Sel.Name == "Now" || n.Sel.Name == "Since" {
					v.addAt(n, fn.Name.Name+": the saved state depends on the time")
				}
			case *ast.CallExpr:
				if base, names := selectorChain(n.Fun); base == recvName(fn) && len(names) > 0 && wiring[names[0]] {
					v.addAt(n, fn.Name.Name+": the saved state depends on "+names[0])
				}
			}

			return true
		})
	}
}

// uncounted looks for stores and cells built without a counter. One that goes
// into a field Snapshot does not read needs none.
func (v *versioned) uncounted() {
	for _, fn := range allFuncs(v.p) {
		if fn.Body == nil {
			continue
		}

		unsaved := map[ast.Expr]bool{}

		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if kv, ok := n.(*ast.KeyValueExpr); ok {
				if id, ok := kv.Key.(*ast.Ident); ok && !v.read[id.Name] {
					unsaved[kv.Value] = true
				}
			}

			if c, ok := n.(*ast.CallExpr); ok && !unsaved[c] && v.buildsUncounted(fn, c) {
				v.addAt(c, fn.Name.Name+": a store without memstore.WithCounter")
			}

			return true
		})
	}
}

func (v *versioned) buildsUncounted(fn *ast.FuncDecl, c *ast.CallExpr) bool {
	f := v.p.files[v.p.declFile[fn]]

	if name, ok := isPkgSel(genericBase(c.Fun), importName(f, memstorePath)); ok {
		return name == "New" && len(c.Args) == 0 || name == "NewCell" && len(c.Args) == 1
	}

	name, ok := isPkgSel(genericBase(c.Fun), importName(f, itemindexPath))

	return ok && name == "NewItems" && len(c.Args) == 1
}

// writtenAfterSet looks for a write to a variable that was handed to a store
// and is not handed to it again: the store does not see it.
func (v *versioned) writtenAfterSet() {
	for _, fn := range allFuncs(v.p) {
		if fn.Body == nil {
			continue
		}

		set := map[string]bool{}
		written := map[string][]ast.Node{}

		ast.Inspect(fn.Body, func(n ast.Node) bool {
			for _, name := range assignedNames(n) {
				delete(set, name)
			}

			if n != nil {
				ws, _ := writes(n)
				for _, w := range ws {
					if base, names := selectorChain(w); len(names) > 0 && set[base] {
						written[base] = append(written[base], n)
					}
				}
			}

			// After an if on SetIfAbsent the value is one that was not stored.
			if s, ok := n.(*ast.IfStmt); ok && handedToSet(s.Cond) != "" {
				return false
			}

			if name := handedToSet(n); name != "" {
				set[name] = true
				delete(written, name)
			}

			return true
		})

		for name, nodes := range written {
			for _, n := range nodes {
				v.addAt(n, fn.Name.Name+": "+name+" is written after Set")
			}
		}
	}
}

// assignedNames returns the variables an assignment gives a new value.
func assignedNames(n ast.Node) []string {
	as, ok := n.(*ast.AssignStmt)
	if !ok {
		return nil
	}

	var out []string

	for _, l := range as.Lhs {
		if id, ok := l.(*ast.Ident); ok {
			out = append(out, id.Name)
		}
	}

	return out
}

// handedToSet returns the variable a store.Set(key, x) or SetIfAbsent stores.
func handedToSet(n ast.Node) string {
	c, ok := n.(*ast.CallExpr)
	if !ok || len(c.Args) != 2 { //nolint:mnd // key and value
		return ""
	}

	sel, ok := c.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Set" && sel.Sel.Name != "SetIfAbsent" {
		return ""
	}

	if id, ok := c.Args[1].(*ast.Ident); ok {
		return id.Name
	}

	return ""
}

// fields checks the state fields of typ, which is the root or a struct the
// root holds once.
func (v *versioned) fields(typ string) {
	f := v.p.file(typ)

	for _, fl := range v.stateFields(typ) {
		if emb := v.embeddedStruct(fl); emb != "" {
			if !v.seen[emb] {
				v.seen[emb] = true
				v.fields(emb)
			}

			continue
		}

		if !v.read[fl.name] {
			continue
		}

		switch {
		case heldType(f, fl.typ) != nil:
			if w := v.assigned(fl.name); w != "" {
				v.add(fl, typ, "store replaced in "+w)
			}

			v.stored(heldType(f, fl.typ))
		case v.isMetricStore(f, fl.typ):
			v.metrics = append(v.metrics, fl.name)
		case v.localStruct(fl.typ) != "" && !v.seen[v.localStruct(fl.typ)]:
			if w := v.assigned(fl.name); w != "" {
				v.add(fl, typ, "replaced in "+w)
			}

			v.seen[v.localStruct(fl.typ)] = true
			v.fields(v.localStruct(fl.typ))
		default:
			if w := v.assigned(fl.name); w != "" {
				v.add(fl, typ, "written outside a store in "+w)
			} else if !scalar(fl.typ) {
				v.add(fl, typ, "not a store")
			}
		}
	}
}

func (v *versioned) localStruct(e ast.Expr) string {
	if id, ok := derefType(e).(*ast.Ident); ok && v.p.structType(id.Name) != nil {
		return id.Name
	}

	return ""
}

func scalar(e ast.Expr) bool {
	id, ok := e.(*ast.Ident)

	return ok && slices.Contains([]string{"string", "bool", "int", "int32", "int64", "uint64", "float64"}, id.Name)
}

func (v *versioned) isMetricStore(f *ast.File, e ast.Expr) bool {
	name, ok := isPkgSel(derefType(e), importName(f, metricStorePath))

	return ok && name == "Store"
}

// heldType returns the T of a memstore.Store[T] or memstore.Cell[T], or nil.
func heldType(f *ast.File, e ast.Expr) ast.Expr {
	if elem, ok := isMemstore(f, derefType(e)); ok {
		return elem
	}

	if x, ok := derefType(e).(*ast.IndexExpr); ok {
		if name, ok := isPkgSel(x.X, importName(f, memstorePath)); ok && name == "Cell" {
			return x.Index
		}
	}

	return nil
}

// stored looks for state a value of a store keeps behind a lock or an atomic
// of its own.
func (v *versioned) stored(elem ast.Expr) {
	switch x := derefType(elem).(type) {
	case *ast.MapType:
		v.stored(x.Value)
	case *ast.ArrayType:
		v.stored(x.Elt)
	case *ast.Ident:
		st := v.p.structType(x.Name)
		if st == nil || v.seen["stored "+x.Name] {
			return
		}

		v.seen["stored "+x.Name] = true

		for _, fl := range fields(st) {
			f := v.p.file(x.Name)

			switch k := syncKind(f, fl.typ); {
			case k != "" && k != "memstore":
				v.add(fl, x.Name, "stored value with its own "+k)
			case heldType(f, fl.typ) != nil:
				v.stored(heldType(f, fl.typ))
			default:
				v.stored(fl.typ)
			}
		}
	}
}

// assigned names a function that writes a field called name after the
// service was built.
func (v *versioned) assigned(name string) string {
	for _, fn := range allFuncs(v.p) {
		if v.install[fn] || fn.Body == nil {
			continue
		}

		found := false

		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if n == nil {
				return true
			}

			ws, _ := writes(n)
			for _, w := range ws {
				if _, names := selectorChain(w); len(names) > 0 && names[0] == name {
					found = true
				}
			}

			if c, ok := n.(*ast.CallExpr); ok {
				if sel, ok := c.Fun.(*ast.SelectorExpr); ok && slices.Contains([]string{"Add", "Store", "CompareAndSwap", "Swap"}, sel.Sel.Name) {
					if in, ok := sel.X.(*ast.SelectorExpr); ok && in.Sel.Name == name {
						found = true
					}
				}
			}

			return !found
		})

		if found {
			return fn.Name.Name
		}
	}

	return ""
}

// allFuncs returns every function and method of p in a fixed order.
func allFuncs(p *goPkg) []*ast.FuncDecl {
	var out []*ast.FuncDecl

	for _, n := range slices.Sorted(maps.Keys(p.funcs)) {
		out = append(out, p.funcs[n])
	}

	for _, t := range slices.Sorted(maps.Keys(p.methods)) {
		for _, n := range slices.Sorted(maps.Keys(p.methods[t])) {
			out = append(out, p.methods[t][n])
		}
	}

	return out
}

// installOnly returns the constructors, Restore, and the functions only they
// call.
func installOnly(p *goPkg, root string) map[*ast.FuncDecl]bool {
	out := map[*ast.FuncDecl]bool{p.methods[root]["Restore"]: true}

	for name, fn := range p.funcs {
		if isCtorName(name) {
			out[fn] = true
		}
	}

	callers := map[string][]*ast.FuncDecl{}

	for _, fn := range allFuncs(p) {
		if fn.Body == nil {
			continue
		}

		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.SelectorExpr:
				callers[n.Sel.Name] = append(callers[n.Sel.Name], fn)
			case *ast.Ident:
				callers[n.Name] = append(callers[n.Name], fn)
			}

			return true
		})
	}

	for grew := true; grew; {
		grew = false

		for _, fn := range allFuncs(p) {
			from := callers[fn.Name.Name]
			if out[fn] || ast.IsExported(fn.Name.Name) || len(from) == 0 {
				continue
			}

			if !slices.ContainsFunc(from, func(c *ast.FuncDecl) bool { return !out[c] }) {
				out[fn], grew = true, true
			}
		}
	}

	return out
}
