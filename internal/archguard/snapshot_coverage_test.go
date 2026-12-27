package archguard

import (
	"go/ast"
	"go/token"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// snapshotCoverageClasses are the classes a snapshot-coverage line may
// have: debt names an open issue; the others say why the field needs no
// place in the snapshot (derived names the Restore function that rebuilds
// it, covered the function that saves it another way).
func snapshotCoverageClasses() []string {
	return []string{classDebt, "transient", "derived", "static", "callback", "covered"}
}

// TestGuardSnapshotCoverage keeps every piece of provider state in the
// snapshot: each state field of a Snapshottable provider type (one with
// Snapshot and Restore methods), and each unexported state field of a
// struct of the same package reachable from it (stored elements, nested
// state), is read somewhere in the Snapshot call graph or has a line. A
// state field is data: maps, slices, stores, atomics, scalars, time values,
// structs of the package and pointers to outside values such as keys.
// Locks, channels, functions, interfaces, options and pointers to other
// emulator components are wiring, not state. Lines are
// <pkg>.<Type>.<field>.
func TestGuardSnapshotCoverage(t *testing.T) {
	s := repo(t)
	kinds := moduleTypeKinds(t, s)
	pkgs := s.packages(t, prodFiles(s.files, []string{"providers/"}))

	var sites []site
	for _, p := range pkgs {
		sites = append(sites, snapshotCoverageSites(p, kinds)...)
	}

	checkRatchetClasses(t, "snapshot_coverage", sites, snapshotCoverageClasses()...)
}

func TestSnapshotCoverageFixtures(t *testing.T) {
	kinds := moduleTypeKinds(t, repo(t))

	pkgFixtures(t, "snapcover", func(pkgs []*goPkg) []site {
		var out []site
		for _, p := range pkgs {
			out = append(out, snapshotCoverageSites(p, kinds)...)
		}

		return out
	})
}

// moduleTypeKinds maps each package of the module to its declared type
// names and their kind: "interface", "func", "struct", "seam" (a struct
// that holds only wiring: interfaces, functions, channels and locks) or
// "other".
func moduleTypeKinds(t *testing.T, s *source) map[string]map[string]string {
	t.Helper()

	out := map[string]map[string]string{}
	specs := map[string]map[string]*ast.TypeSpec{}
	files := map[string]map[string]*ast.File{}

	for _, rel := range prodFiles(s.files, []string{""}, "contrib/") {
		f, err := s.parse(rel)
		if err != nil {
			t.Fatal(err)
		}

		ip := modulePath + "/" + path.Dir(rel)

		for _, d := range f.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok || gd.Tok != token.TYPE {
				continue
			}

			for _, spec := range gd.Specs {
				ts := spec.(*ast.TypeSpec) //nolint:forcetypeassert // a type declaration holds type specs

				if out[ip] == nil {
					out[ip], specs[ip], files[ip] = map[string]string{}, map[string]*ast.TypeSpec{}, map[string]*ast.File{}
				}

				out[ip][ts.Name.Name] = typeKind(ts.Type)
				specs[ip][ts.Name.Name], files[ip][ts.Name.Name] = ts, f
			}
		}
	}

	for ip, kinds := range out {
		for name, kind := range kinds {
			if kind == "struct" && onlyWiring(files[ip][name], specs[ip][name].Type.(*ast.StructType), kinds) { //nolint:forcetypeassert // kind is struct
				kinds[name] = "seam"
			}
		}
	}

	return out
}

// onlyWiring reports whether every field of st is an interface, function,
// channel or lock, so the struct carries no data.
func onlyWiring(f *ast.File, st *ast.StructType, kinds map[string]string) bool {
	fs := fields(st)
	if len(fs) == 0 {
		return false
	}

	for _, fl := range fs {
		switch syncKind(f, fl.typ) {
		case "mutex", "rwmutex", "once", "chan":
			continue
		}

		switch x := derefType(fl.typ).(type) {
		case *ast.FuncType, *ast.InterfaceType:
		case *ast.Ident:
			if k := kinds[x.Name]; k != "interface" && k != "func" {
				return false
			}
		default:
			return false
		}
	}

	return true
}

func typeKind(e ast.Expr) string {
	switch e.(type) {
	case *ast.InterfaceType:
		return "interface"
	case *ast.FuncType:
		return "func"
	case *ast.StructType:
		return "struct"
	}

	return "other"
}

func snapshotCoverageSites(p *goPkg, kinds map[string]map[string]string) []site {
	var out []site

	for _, root := range slices.Sorted(maps.Keys(p.methods)) {
		ms := p.methods[root]
		if ms["Snapshot"] == nil || ms["Restore"] == nil || p.structType(root) == nil {
			continue
		}

		c := coverage{p: p, kinds: kinds, read: snapshotReads(p, ms["Snapshot"]), seen: map[string]bool{root: true}}
		c.check(root, true)

		out = append(out, c.out...)
	}

	return out
}

// coverage walks the structs a Snapshottable type's saved fields lead to.
type coverage struct {
	p     *goPkg
	kinds map[string]map[string]string
	local map[string]string
	read  map[string]bool
	seen  map[string]bool
	out   []site
}

// check reports the state fields of struct typ that the Snapshot call graph
// does not read: every one when all is set (the Snapshottable type itself),
// else only unexported ones (encoding/json saves the exported fields of a
// stored struct). An embedded struct's fields count as typ's own. Only saved
// fields are followed further: a field that has a line already covers what
// it holds.
func (c *coverage) check(typ string, all bool) {
	for _, f := range c.stateFields(typ) {
		if emb := c.embeddedStruct(f); emb != "" {
			if !c.seen[emb] {
				c.seen[emb] = true
				c.check(emb, all)
			}

			continue
		}

		if (all || !ast.IsExported(f.name)) && !c.read[f.name] {
			c.out = append(c.out, site{key: c.p.dir + "." + typ + "." + f.name, pos: c.p.pos(f.node)})

			continue
		}

		c.descend(f.typ)
	}
}

// embeddedStruct returns the name of the package struct f embeds, or "".
func (c *coverage) embeddedStruct(f field) string {
	if len(f.node.Names) != 0 {
		return ""
	}

	if id, ok := derefType(f.typ).(*ast.Ident); ok && c.p.structType(id.Name) != nil {
		return id.Name
	}

	return ""
}

// descend visits the structs of the package a saved field holds, through
// pointers, maps, slices, arrays and stores.
func (c *coverage) descend(typ ast.Expr) {
	switch x := derefType(typ).(type) {
	case *ast.Ident:
		if c.seen[x.Name] || c.p.structType(x.Name) == nil {
			return
		}

		c.seen[x.Name] = true
		c.check(x.Name, false)
	case *ast.MapType:
		c.descend(x.Value)
	case *ast.ArrayType:
		c.descend(x.Elt)
	case *ast.IndexExpr:
		c.descend(x.Index)
	case *ast.IndexListExpr:
		for _, i := range x.Indices {
			c.descend(i)
		}
	}
}

// localKind returns the kind of a type declared in the package.
func (c *coverage) localKind(name string) string {
	if c.local == nil {
		c.local = map[string]string{}
		for n, ts := range c.p.types {
			c.local[n] = typeKind(ts.Type)
		}
	}

	if st := c.p.structType(name); st != nil && onlyWiring(c.p.file(name), st, c.local) {
		return "seam"
	}

	return c.local[name]
}

// stateFields returns the fields of struct typ that hold data.
func (c *coverage) stateFields(typ string) []field {
	f := c.p.file(typ)

	var out []field

	for _, fl := range fields(c.p.structType(typ)) {
		if c.isState(f, fl.typ) {
			out = append(out, fl)
		}
	}

	return out
}

// snapshotReads returns the selector names read in the Snapshot call graph.
func snapshotReads(p *goPkg, snap *ast.FuncDecl) map[string]bool {
	read := map[string]bool{}

	for fn := range snapshotCalls(p, snap) {
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok {
				read[sel.Sel.Name] = true
			}

			return true
		})
	}

	return read
}

// snapshotCalls returns the Snapshot call graph: Snapshot, every function or
// method of the package it calls or names, and every MarshalJSON and every
// Encode of a snapshot.Frozen of the package (encoding/json and the export
// call them).
func snapshotCalls(p *goPkg, snap *ast.FuncDecl) map[*ast.FuncDecl]bool {
	byName := map[string][]*ast.FuncDecl{}

	for _, fn := range allFuncs(p) {
		byName[fn.Name.Name] = append(byName[fn.Name.Name], fn)
	}

	queue := slices.Concat([]*ast.FuncDecl{snap}, byName["MarshalJSON"], byName["Encode"])
	seen := map[*ast.FuncDecl]bool{}

	for len(queue) > 0 {
		fn := queue[0]
		queue = queue[1:]

		if seen[fn] || fn.Body == nil {
			continue
		}

		seen[fn] = true

		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.SelectorExpr:
				queue = append(queue, byName[n.Sel.Name]...)
			case *ast.Ident:
				queue = append(queue, byName[n.Name]...)
			}

			return true
		})
	}

	return seen
}

// isState reports whether a field type in file f holds data rather than
// wiring. Locks, channels, functions, interfaces, structs holding only those,
// options, clocks, contexts, loggers and other emulator components are
// wiring; a map, slice or array is data when its elements are.
func (c *coverage) isState(f *ast.File, typ ast.Expr) bool {
	switch syncKind(f, typ) {
	case "mutex", "rwmutex", "once", "waitgroup", "cond", "pool", "chan":
		return false
	case "memstore", "syncmap", "atomic":
		return true
	}

	switch x := derefType(typ).(type) {
	case *ast.FuncType, *ast.InterfaceType, *ast.ChanType:
		return false
	case *ast.MapType:
		return c.isState(f, x.Value)
	case *ast.ArrayType:
		return c.isState(f, x.Elt)
	case *ast.Ident:
		ts, ok := c.p.types[x.Name]
		if !ok {
			return x.Name != "error" && x.Name != "any"
		}

		if ts.Assign.IsValid() {
			return c.isState(c.p.file(x.Name), ts.Type) // an alias is what it names
		}

		k := c.localKind(x.Name)

		return k != "interface" && k != "func" && k != "seam"
	case *ast.SelectorExpr:
		return c.isStateSelector(f, x)
	}

	return true
}

// isStateSelector classifies a type from another package. Values from
// internal building blocks, from driver packages and from outside the
// module (keys, certificates, times) are data; interfaces, named function
// types, config, contexts, loggers and other emulator components are wiring.
func (c *coverage) isStateSelector(f *ast.File, sel *ast.SelectorExpr) bool {
	x, ok := sel.X.(*ast.Ident)
	if !ok {
		return true
	}

	var ip string

	for _, imp := range f.Imports {
		if p, err := strconv.Unquote(imp.Path.Value); err == nil && importName(f, p) == x.Name {
			ip = p
		}
	}

	if k := c.kinds[ip][sel.Sel.Name]; k == "interface" || k == "func" || k == "seam" {
		return false
	}

	switch {
	case ip == modulePath+"/internal/memstore" && sel.Sel.Name == "Counter":
		return false // counts the writes of the state, see versioned_state_test.go
	case ip == "context" || ip == "log/slog" || ip == "log" || ip == "io" || ip == "net/http":
		return false
	case ip == modulePath+"/config":
		return false
	case strings.HasPrefix(ip, modulePath+"/internal/"):
		return true
	case strings.HasPrefix(ip, modulePath+"/"):
		return driverImport.MatchString(ip)
	}

	return true
}
