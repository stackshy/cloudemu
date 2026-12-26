package archguard

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestGuardServerStoredFields freezes the shape of the state that still sits
// outside the providers. TestGuardServerState lists the fields that hold it
// (a map, a store), so a new field in a type such a holder stores adds no line
// there. This guard counts the fields of every struct type reachable from a
// debt or lock line of testdata/server_state.txt through maps, slices,
// pointers, stores, named types and struct fields, also into another package
// under server/.
// Ratchet testdata/server_stored_fields.txt, keyed <dir>.<Type>.
func TestGuardServerStoredFields(t *testing.T) {
	s := repo(t)
	pkgs := s.packages(t, prodFiles(s.files, serverStateScope(), testSupport()...))

	lines, err := readRatchet(filepath.Join("testdata", "server_state.txt"))
	if err != nil {
		t.Fatal(err)
	}

	checkRatchetClasses(t, "server_stored_fields", storedFieldSites(pkgs, debtHolders(lines)), classDebt)
}

func TestServerStoredFieldsFixtures(t *testing.T) {
	pkgFixtures(t, "server_stored_fields", func(pkgs []*goPkg) []site {
		return storedFieldSites(pkgs, map[string]bool{"server/aws/widgets.Handler.widgets": true, "server/aws/widgets.Handler.parts": true})
	})
}

// debtHolders returns the <dir>.<Type>.<field> keys of the debt and lock
// lines: the holders whose state moves to a provider. Process, static and
// interceptor state is right where it is.
func debtHolders(lines []ratchetLine) map[string]bool {
	out := map[string]bool{}

	for _, l := range lines {
		if l.Class == classDebt || l.Class == classLock {
			out[l.Path] = true
		}
	}

	return out
}

// storedFieldSites returns a site <dir>.<Type> for every field of every
// struct type reachable from a holder field.
func storedFieldSites(pkgs []*goPkg, holders map[string]bool) []site {
	w := storedWalk{byPath: map[string]*goPkg{}, seen: map[*goPkg]map[string]bool{}}
	for _, p := range pkgs {
		w.byPath[modulePath+"/"+p.dir], w.seen[p] = p, map[string]bool{}
	}

	for _, p := range pkgs {
		for typ := range p.types {
			for _, f := range fields(p.structType(typ)) {
				if holders[p.dir+"."+typ+"."+f.name] {
					w.walk(p, p.file(typ), f.typ)
				}
			}
		}
	}

	var out []site

	for _, p := range pkgs {
		for _, typ := range slices.Sorted(maps.Keys(w.seen[p])) {
			for _, f := range deepFields(p.structType(typ)) {
				out = append(out, site{key: p.dir + "." + typ, pos: p.pos(f.node)})
			}
		}
	}

	return out
}

// storedWalk collects the types a holder stores, by package.
type storedWalk struct {
	byPath map[string]*goPkg
	seen   map[*goPkg]map[string]bool
}

// walk adds every type the type expression e of file f in p names, at any
// depth, and follows a type of another package under server/. Function types
// carry no state, and a driver or provider type is where state belongs.
func (w storedWalk) walk(p *goPkg, f *ast.File, e ast.Expr) {
	ast.Inspect(e, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncType, *ast.InterfaceType:
			return false
		case *ast.SelectorExpr:
			if other := w.imported(f, n); other != nil {
				w.add(other, n.Sel.Name)
			}

			return false
		case *ast.Field:
			w.walk(p, f, n.Type) // a field name is not a type

			return false
		case *ast.Ident:
			w.add(p, n.Name)
		}

		return true
	})
}

func (w storedWalk) add(p *goPkg, name string) {
	if ts, ok := p.types[name]; ok && !w.seen[p][name] {
		w.seen[p][name] = true
		w.walk(p, p.file(name), ts.Type)
	}
}

// imported returns the package under server/ that sel names in f, or nil.
func (w storedWalk) imported(f *ast.File, sel *ast.SelectorExpr) *goPkg {
	for ip, p := range w.byPath {
		if !strings.HasPrefix(p.dir, "server/") {
			continue
		}

		if _, ok := isPkgSel(sel, importName(f, ip)); ok {
			return p
		}
	}

	return nil
}

// deepFields returns the fields of st and of the anonymous structs in it.
func deepFields(st *ast.StructType) []field {
	var out []field

	for _, f := range fields(st) {
		out = append(out, f)

		ast.Inspect(f.typ, func(n ast.Node) bool {
			if inner, ok := n.(*ast.StructType); ok {
				out = append(out, deepFields(inner)...)

				return false
			}

			return true
		})
	}

	return out
}

// TestServerStoredFieldsGrowth proves a field added to a stored type fails, at
// any depth, and a field of a type nothing stores does not.
func TestServerStoredFieldsGrowth(t *testing.T) {
	const before = `package topics

type Handler struct{ topics map[string]*topic }
type topic struct{ name string; revs []revision }
type revision struct{ id string }
type request struct{ Name string }
`

	check := func(pkgs []*goPkg) []site {
		return storedFieldSites(pkgs, map[string]bool{"server/gcp/topics.Handler.topics": true})
	}

	for name, tc := range map[string]struct{ old, new, want string }{
		"stored-type":  {"revs []revision", "revs []revision; deleted bool", "server/gcp/topics.topic: it holds 3 sites"},
		"nested-type":  {"id string", "id string; seq int", "server/gcp/topics.revision: it holds 2 sites"},
		"new-type":     {"id string }", "id string; by author }\ntype author struct{ name string }", "new server_stored_fields site server/gcp/topics.author"},
		"holder":       {"topics map[string]*topic", "topics map[string]*topic; db any", ""},
		"request":      {"Name string", "Name string; Labels map[string]string", ""},
		"field-rename": {"id string", "key string", ""},
	} {
		t.Run(name, func(t *testing.T) {
			checkGrowth(t, "server_stored_fields", "server/gcp/topics", before, strings.Replace(before, tc.old, tc.new, 1), tc.want, check)
		})
	}
}

// checkGrowth freezes the sites check finds in the package source before, as
// a ratchet does, and compares them with the source after: a problem that
// contains want is reported, or none when want is empty.
func checkGrowth(t *testing.T, rule, dir, before, after, want string, check func([]*goPkg) []site) {
	t.Helper()

	if before == after {
		t.Fatal("the change does not apply")
	}

	sites := func(src string) []site {
		fset := token.NewFileSet()

		f, err := parser.ParseFile(fset, dir+"/handler.go", src, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}

		return check([]*goPkg{newGoPkg(fset, dir, map[string]*ast.File{dir + "/handler.go": f})})
	}

	counts := map[string]int{}
	for _, s := range sites(before) {
		counts[s.key]++
	}

	var lines []ratchetLine
	for _, key := range slices.Sorted(maps.Keys(counts)) {
		lines = append(lines, ratchetLine{Path: key, Class: classDebt, Issue: "G1", Note: "x", Count: counts[key]})
	}

	problems, _ := compareRatchet(rule, lines, sites(after))
	if want == "" {
		if len(problems) != 0 {
			t.Fatalf("problems = %q, want none", problems)
		}

		return
	}

	if !slices.ContainsFunc(problems, func(p string) bool { return strings.Contains(p, want) }) {
		t.Fatalf("problems = %q, want one with %q", problems, want)
	}

	if !strings.Contains(problems[0], "providers/<cloud>/<svc>") {
		t.Errorf("the message %q does not say where the change belongs", problems[0])
	}
}
