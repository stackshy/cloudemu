package archguard

import (
	"go/ast"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// storageScope is where the storage guards look: every provider package,
// providers/kubernetes included, and services/**, whose driver packages
// declare many of the stored types.
func storageScope() []string { return []string{"providers/", "services/"} }

// TestGuardStoredTypesHoldNoLock keeps locks, atomics, channels and funcs out
// of stored values. A stored type is the V of a memstore.Store[V] or the T of
// a memstore.Cell[T] field in providers/** or services/**. No field
// reachable from it, through pointers, slices, maps, arrays and named types
// of providers/** and services/**, is a sync type, a sync/atomic type, a
// channel, a func (context.CancelFunc included) or a time.Timer or
// time.Ticker. A nested memstore.Store or memstore.Cell locks itself and is
// allowed; an interface is not followed. A stored value is cloned on every
// write, and a clone of a lock or a running handle is a bug: runtime handles
// live in provider-level maps tagged state:"transient". Lines are path:Type
// of the struct (or of the type holding the store field, when the stored
// type itself is a func or a channel), each with the migration commit that
// removes it.
func TestGuardStoredTypesHoldNoLock(t *testing.T) {
	s := repo(t)
	sites, groups := storedLockSites(s.packages(t, prodFiles(s.files, storageScope())))

	checkStorageRatchet(t, "stored_types", sites, groups)
}

func TestStoredTypesHoldNoLockFixtures(t *testing.T) {
	pkgFixtures(t, "storedlock", func(pkgs []*goPkg) []site {
		sites, _ := storedLockSites(pkgs)

		return sites
	})
}

// typeWalk follows the types reachable from the stored types.
type typeWalk struct {
	byPath map[string]*goPkg // import path -> package
	seen   map[string]bool   // dir.Type of each struct already walked
	onPath map[string]bool   // dir.Type of the named non-struct types being walked
	sites  []site
	groups map[string]string // site key -> migration commit of the first stored type that reaches it
	group  string
}

// holder is where a bad field is reported: the struct that declares it.
type holder struct {
	key string // path:Type
	pos string // path:line
}

// storeRoot is one store or cell field and its element type.
type storeRoot struct {
	p     *goPkg
	file  *ast.File
	elem  ast.Expr
	owner holder
	group string
}

// storedLockSites returns a site for every bad field reachable from a
// stored type, and the migration commit of each site key. Roots are walked
// in migration order, so a type several groups reach belongs to the first.
func storedLockSites(pkgs []*goPkg) ([]site, map[string]string) {
	w := &typeWalk{byPath: map[string]*goPkg{}, seen: map[string]bool{}, onPath: map[string]bool{}, groups: map[string]string{}}

	var roots []storeRoot

	for _, p := range pkgs {
		w.byPath[modulePath+"/"+p.dir] = p

		for _, name := range slices.Sorted(maps.Keys(p.types)) {
			for _, f := range fields(p.structType(name)) {
				if _, elem, ok := memstoreType(p.file(name), f.typ); ok {
					roots = append(roots, storeRoot{p: p, file: p.file(name), elem: elem,
						owner: holder{key: p.typeFile[name] + ":" + name, pos: p.pos(f.node)}, group: migrationGroup(p.dir)})
				}
			}
		}
	}

	slices.SortStableFunc(roots, func(a, b storeRoot) int { return strings.Compare(a.group, b.group) })

	for _, r := range roots {
		w.group = r.group
		w.walk(r.p, r.file, r.elem, r.owner)
	}

	return w.sites, w.groups
}

func (w *typeWalk) report(h holder) {
	w.sites = append(w.sites, site{key: h.key, pos: h.pos})
	if _, ok := w.groups[h.key]; !ok {
		w.groups[h.key] = w.group
	}
}

// walk follows type expression e of package p, written in file f, and
// reports a bad part at h.
func (w *typeWalk) walk(p *goPkg, f *ast.File, e ast.Expr, h holder) {
	switch x := e.(type) {
	case *ast.StarExpr:
		w.walk(p, f, x.X, h)
	case *ast.ParenExpr:
		w.walk(p, f, x.X, h)
	case *ast.ArrayType:
		w.walk(p, f, x.Elt, h)
	case *ast.MapType:
		w.walk(p, f, x.Key, h)
		w.walk(p, f, x.Value, h)
	case *ast.ChanType, *ast.FuncType:
		w.report(h)
	case *ast.StructType:
		for _, fl := range fields(x) {
			w.walk(p, f, fl.typ, holder{key: h.key, pos: p.pos(fl.node)})
		}
	case *ast.Ident:
		w.named(p, x.Name, h)
	case *ast.SelectorExpr:
		w.foreign(f, x, h)
	case *ast.IndexExpr:
		w.generic(p, f, x.X, []ast.Expr{x.Index}, h)
	case *ast.IndexListExpr:
		w.generic(p, f, x.X, x.Indices, h)
	}
}

// generic follows an instantiated type: a memstore.Store or Cell locks
// itself and its element is a stored type of its own; anything else is
// followed with its type arguments.
func (w *typeWalk) generic(p *goPkg, f *ast.File, base ast.Expr, args []ast.Expr, h holder) {
	if sel, ok := isPkgSel(base, importName(f, modulePath+"/internal/memstore")); ok && (sel == "Store" || sel == "Cell") {
		return
	}

	w.walk(p, f, base, h)

	for _, a := range args {
		w.walk(p, f, a, h)
	}
}

// named follows a named type of p. A struct is walked once, with each field
// reported at the struct; any other named type belongs to the field that
// holds it.
func (w *typeWalk) named(p *goPkg, name string, h holder) {
	ts := p.types[name]
	if ts == nil {
		return
	}

	key := p.dir + "." + name

	st, ok := ts.Type.(*ast.StructType)
	if !ok {
		if !w.onPath[key] {
			w.onPath[key] = true
			w.walk(p, p.file(name), ts.Type, h)
			delete(w.onPath, key)
		}

		return
	}

	if w.seen[key] {
		return
	}

	w.seen[key] = true

	for _, fl := range fields(st) {
		w.walk(p, p.file(name), fl.typ, holder{key: p.typeFile[name] + ":" + name, pos: p.pos(fl.node)})
	}
}

// foreign follows a type of another package: the sync, sync/atomic,
// context and time types that hold a lock, a func or a channel are bad; a
// type of a scanned package is followed; anything else is not.
func (w *typeWalk) foreign(f *ast.File, sel *ast.SelectorExpr, h holder) {
	pkg, ok := sel.X.(*ast.Ident)
	if !ok {
		return
	}

	path := importPath(f, pkg.Name)

	switch {
	case path == "sync" || path == "sync/atomic":
		w.report(h)
	case path == "context" && (sel.Sel.Name == "CancelFunc" || sel.Sel.Name == "CancelCauseFunc"):
		w.report(h)
	case path == "time" && (sel.Sel.Name == "Timer" || sel.Sel.Name == "Ticker"):
		w.report(h)
	case w.byPath[path] != nil:
		w.named(w.byPath[path], sel.Sel.Name, h)
	}
}

// importPath returns the import path f uses under name, or "".
func importPath(f *ast.File, name string) string {
	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}

		if imp.Name != nil && imp.Name.Name == name || imp.Name == nil && p[strings.LastIndex(p, "/")+1:] == name {
			return p
		}
	}

	return ""
}

// AWS packages migrated by WS4-22 (compute, storage, networking and
// messaging); every other AWS package is WS4-23 (analytics, databases,
// security and management).
func awsFirstGroup() []string {
	return []string{
		"apprunner", "batch", "dynamodb", "ec2", "ecr", "ecs", "efs", "eks", "eventbridge", "kinesis", "lambda",
		"networkfirewall", "route53resolver", "s3", "sesv2", "sfn", "sns", "sqs", "vpc", "vpclattice",
	}
}

// migrationGroup is the commit that migrates the stores of package dir.
func migrationGroup(dir string) string {
	parts := strings.Split(dir, "/")
	if len(parts) < 2 || parts[0] != "providers" {
		return "WS4-26"
	}

	switch parts[1] {
	case "aws":
		if len(parts) > 2 && slices.Contains(awsFirstGroup(), parts[2]) {
			return "WS4-22"
		}

		return "WS4-23"
	case "azure":
		return "WS4-24"
	case "gcp":
		return "WS4-25"
	}

	return "WS4-26"
}

// checkStorageRatchet is checkRatchet for the storage guards, whose debt
// lines are grouped by the migration commit that removes them: each line's
// note is the commit groups gives its key, or the commit of its package.
func checkStorageRatchet(t *testing.T, rule string, sites []site, groups map[string]string) {
	t.Helper()

	checkRatchet(t, rule, sites)

	lines, err := readRatchet(filepath.Join("testdata", rule+".txt"))
	if err != nil {
		t.Fatal(err)
	}

	for _, l := range lines {
		if l.Class != classDebt {
			continue
		}

		want, ok := groups[l.Path]
		if !ok {
			want = migrationGroup(filepath.ToSlash(filepath.Dir(strings.SplitN(l.Path, ":", 2)[0])))
		}

		if l.Issue != "A10" || l.Note != want {
			t.Errorf("testdata/%s.txt:%d: %s: want issue A10 and note %s, the commit that migrates it", rule, l.Line, l.Path, want)
		}
	}
}
