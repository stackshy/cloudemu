package archguard

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// scannedModules are the modules besides the root module whose files the
// guards read. The other contrib modules are separate builds with their own
// rules.
var scannedModules = []string{"contrib/terraform"}

// source is the list of Go files of the root module and contrib/terraform,
// walked once per test binary. Files are read and parsed on first use and
// kept, so every guard shares one parse.
type source struct {
	root  string
	fset  *token.FileSet
	files []string // repo-relative, slash-separated, sorted

	mu     sync.Mutex
	parsed map[string]*ast.File
	text   map[string][]byte
}

var (
	repoOnce sync.Once
	repoSrc  *source
	repoErr  error
)

// repo returns the walked source tree.
func repo(t *testing.T) *source {
	t.Helper()

	repoOnce.Do(func() {
		root, err := servetest.RepoRoot()
		if err != nil {
			repoErr = err

			return
		}

		files, err := listGoFiles(root)
		repoSrc = &source{root: root, fset: token.NewFileSet(), files: files,
			parsed: map[string]*ast.File{}, text: map[string][]byte{}}
		repoErr = err
	})

	if repoErr != nil {
		t.Fatal(repoErr)
	}

	return repoSrc
}

// listGoFiles walks the root module and the scanned modules. It skips
// testdata, vendor, hidden and underscore directories, and nested modules
// that are not scanned.
func listGoFiles(root string) ([]string, error) {
	var out []string

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		rel := filepath.ToSlash(strings.TrimPrefix(strings.TrimPrefix(path, root), string(filepath.Separator)))

		if d.IsDir() {
			if rel == "" {
				return nil
			}

			if skipDir(path, rel, d.Name()) {
				return filepath.SkipDir
			}

			return nil
		}

		if strings.HasSuffix(rel, ".go") {
			out = append(out, rel)
		}

		return nil
	})

	sort.Strings(out)

	return out, err
}

func skipDir(path, rel, name string) bool {
	switch {
	case name == "testdata" || name == "vendor" || name == "node_modules":
		return true
	case strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_"):
		return true
	}

	if _, err := os.Stat(filepath.Join(path, "go.mod")); err == nil {
		for _, m := range scannedModules {
			if rel == m {
				return false
			}
		}

		return true
	}

	return false
}

// read returns the source of rel.
func (s *source) read(rel string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if b, ok := s.text[rel]; ok {
		return b, nil
	}

	b, err := os.ReadFile(filepath.Join(s.root, filepath.FromSlash(rel)))
	if err != nil {
		return nil, err
	}

	s.text[rel] = b

	return b, nil
}

// parse returns the AST of rel, with comments.
func (s *source) parse(rel string) (*ast.File, error) {
	b, err := s.read(rel)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if f, ok := s.parsed[rel]; ok {
		return f, nil
	}

	f, err := parser.ParseFile(s.fset, rel, b, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}

	s.parsed[rel] = f

	return f, nil
}

// filesWith returns the parsed files among rels whose source contains needle.
// The byte search keeps the guards from parsing files they cannot match.
func (s *source) filesWith(t *testing.T, rels []string, needle string) map[string]*ast.File {
	t.Helper()

	out := map[string]*ast.File{}

	for _, rel := range rels {
		b, err := s.read(rel)
		if err != nil {
			t.Fatal(err)
		}

		if !bytes.Contains(b, []byte(needle)) {
			continue
		}

		f, err := s.parse(rel)
		if err != nil {
			t.Fatal(err)
		}

		out[rel] = f
	}

	return out
}

// testFiles returns the _test.go files of rels outside the excluded prefixes.
func testFiles(rels []string, excluded ...string) []string {
	var out []string

	for _, rel := range rels {
		if strings.HasSuffix(rel, "_test.go") && !hasAnyPrefix(rel, excluded) {
			out = append(out, rel)
		}
	}

	return out
}

// goFiles returns rels outside the excluded prefixes.
func goFiles(rels []string, excluded ...string) []string {
	var out []string

	for _, rel := range rels {
		if !hasAnyPrefix(rel, excluded) {
			out = append(out, rel)
		}
	}

	return out
}

func hasAnyPrefix(s string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}

	return false
}

// importName returns the name f uses for the import path, or "" when f does
// not import it.
func importName(f *ast.File, path string) string {
	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil || p != path {
			continue
		}

		if imp.Name != nil {
			return imp.Name.Name
		}

		return path[strings.LastIndex(path, "/")+1:]
	}

	return ""
}

// stringLit returns the value of a string literal expression.
func stringLit(e ast.Expr) (string, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}

	v, err := strconv.Unquote(lit.Value)

	return v, err == nil
}

// position renders a node as path:line.
func (s *source) position(n ast.Node) string {
	p := s.fset.Position(n.Pos())

	return p.Filename + ":" + strconv.Itoa(p.Line)
}

// testSupport are the internal packages that exist only for tests. The
// layering rules do not apply to them.
func testSupport() []string {
	return []string{
		"internal/archguard/", "internal/azurespecgen/", "internal/compat/", "internal/compatgen/", "internal/coveragegen/",
		"internal/drivertest/", "internal/enginetest/", "internal/gcpenumgen/",
		"internal/lifecycle/lifecycletest/",
		"internal/outbound/outboundtest/", "internal/sdkconfig/", "internal/servetest/",
		"internal/snapshot/snapshottest/", "persist/persisttest/",
	}
}

// prodFiles returns the non-test files of rels under one of the included
// prefixes and outside the excluded ones.
func prodFiles(rels, include []string, exclude ...string) []string {
	var out []string

	for _, rel := range rels {
		if strings.HasSuffix(rel, "_test.go") || !hasAnyPrefix(rel, include) || hasAnyPrefix(rel, exclude) {
			continue
		}

		out = append(out, rel)
	}

	return out
}

// declKey names the top-level declaration a site is in: path:Func,
// path:Type.Method, or path:var for package-level values.
func declKey(rel string, d ast.Decl) string {
	fn, ok := d.(*ast.FuncDecl)
	if !ok {
		return rel + ":var"
	}

	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return rel + ":" + fn.Name.Name
	}

	return rel + ":" + recvType(fn.Recv.List[0].Type) + "." + fn.Name.Name
}

func recvType(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.StarExpr:
		return recvType(x.X)
	case *ast.IndexExpr:
		return recvType(x.X)
	case *ast.IndexListExpr:
		return recvType(x.X)
	case *ast.Ident:
		return x.Name
	default:
		return "?"
	}
}

// declSites runs match over every node of each top-level declaration of f and
// returns a site keyed by the declaration for every node it matches.
func declSites(fset *token.FileSet, rel string, f *ast.File, match func(n ast.Node, d ast.Decl) bool) []site {
	var out []site

	for _, d := range f.Decls {
		ast.Inspect(d, func(n ast.Node) bool {
			if n != nil && match(n, d) {
				p := fset.Position(n.Pos())
				out = append(out, site{key: declKey(rel, d), pos: p.Filename + ":" + strconv.Itoa(p.Line)})
			}

			return true
		})
	}

	return out
}

// isPkgSel reports whether e is pkg.<name> for the given import name, and
// returns the name.
func isPkgSel(e ast.Expr, pkg string) (string, bool) {
	sel, ok := e.(*ast.SelectorExpr)
	if !ok || pkg == "" {
		return "", false
	}

	x, ok := sel.X.(*ast.Ident)
	if !ok || x.Name != pkg {
		return "", false
	}

	return sel.Sel.Name, true
}

// ruleSites runs check over the files and returns all sites, sorted by key.
func (s *source) ruleSites(t *testing.T, rels []string, needle string, check func(*token.FileSet, string, *ast.File) []site) []site {
	t.Helper()

	var out []site

	for rel, f := range s.filesWith(t, rels, needle) {
		out = append(out, check(s.fset, rel, f)...)
	}

	sort.Slice(out, func(i, j int) bool { return out[i].key+out[i].pos < out[j].key+out[j].pos })

	return out
}

const fixturePath = "// archguard:path "

// checkFixtures runs check over testdata/src/<rule>/*.go. Every line marked
// "// want" must be flagged, and nothing else. A fixture whose first line is
// "// archguard:path <path>" is checked as if it lived at that repo path.
func checkFixtures(t *testing.T, rule string, check func(*token.FileSet, string, *ast.File) []site) {
	t.Helper()

	paths, err := filepath.Glob(filepath.Join("testdata", "src", rule, "*.go"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no %s fixtures: %v", rule, err)
	}

	fset := token.NewFileSet()

	var want, got []string

	for _, p := range paths {
		src, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}

		f, err := parser.ParseFile(fset, p, src, parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}

		for i, line := range strings.Split(string(src), "\n") {
			if strings.HasSuffix(strings.TrimSpace(line), "// want") {
				want = append(want, p+":"+strconv.Itoa(i+1))
			}
		}

		rel := filepath.ToSlash(p)
		if first, _, _ := strings.Cut(string(src), "\n"); strings.HasPrefix(first, fixturePath) {
			rel = strings.TrimSpace(strings.TrimPrefix(first, fixturePath))
		}

		for _, st := range check(fset, rel, f) {
			got = append(got, st.pos)
		}
	}

	slices.Sort(want)
	slices.Sort(got)
	got = slices.Compact(got)

	if len(want) == 0 || strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("flagged:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

const modulePath = "github.com/stackshy/cloudemu/v2"

// goPkg is the non-test files of one directory with an index of their
// declarations. The state guards need a package at a time: a field is
// written in one file and declared in another.
type goPkg struct {
	dir   string
	fset  *token.FileSet
	files map[string]*ast.File // repo path -> file

	types    map[string]*ast.TypeSpec
	typeFile map[string]string // type name -> repo path
	funcs    map[string]*ast.FuncDecl
	methods  map[string]map[string]*ast.FuncDecl // receiver type -> name -> decl
	declFile map[*ast.FuncDecl]string
}

func newGoPkg(fset *token.FileSet, dir string, files map[string]*ast.File) *goPkg {
	p := &goPkg{dir: dir, fset: fset, files: files, types: map[string]*ast.TypeSpec{}, typeFile: map[string]string{},
		funcs: map[string]*ast.FuncDecl{}, methods: map[string]map[string]*ast.FuncDecl{}, declFile: map[*ast.FuncDecl]string{}}

	for _, rel := range slices.Sorted(maps.Keys(files)) {
		for _, d := range files[rel].Decls {
			switch d := d.(type) {
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					if ts, ok := spec.(*ast.TypeSpec); ok {
						p.types[ts.Name.Name], p.typeFile[ts.Name.Name] = ts, rel
					}
				}
			case *ast.FuncDecl:
				p.declFile[d] = rel

				if d.Recv == nil || len(d.Recv.List) == 0 {
					p.funcs[d.Name.Name] = d

					continue
				}

				recv := recvType(d.Recv.List[0].Type)
				if p.methods[recv] == nil {
					p.methods[recv] = map[string]*ast.FuncDecl{}
				}

				p.methods[recv][d.Name.Name] = d
			}
		}
	}

	return p
}

// file returns the file that declares type name.
func (p *goPkg) file(typeName string) *ast.File { return p.files[p.typeFile[typeName]] }

// structType returns the struct declaration of name, or nil.
func (p *goPkg) structType(name string) *ast.StructType {
	ts, ok := p.types[name]
	if !ok {
		return nil
	}

	st, _ := ts.Type.(*ast.StructType)

	return st
}

// pos renders a node of the package as path:line.
func (p *goPkg) pos(n ast.Node) string {
	at := p.fset.Position(n.Pos())

	return at.Filename + ":" + strconv.Itoa(at.Line)
}

// packages parses rels and groups them by directory.
func (s *source) packages(t *testing.T, rels []string) []*goPkg {
	t.Helper()

	byDir := map[string]map[string]*ast.File{}

	for _, rel := range rels {
		f, err := s.parse(rel)
		if err != nil {
			t.Fatal(err)
		}

		dir := path.Dir(rel)
		if byDir[dir] == nil {
			byDir[dir] = map[string]*ast.File{}
		}

		byDir[dir][rel] = f
	}

	out := make([]*goPkg, 0, len(byDir))

	for _, dir := range slices.Sorted(maps.Keys(byDir)) {
		out = append(out, newGoPkg(s.fset, dir, byDir[dir]))
	}

	return out
}

// field is one field of a struct; an embedded field is named by its type.
type field struct {
	name string
	typ  ast.Expr
	node *ast.Field
}

func fields(st *ast.StructType) []field {
	if st == nil {
		return nil
	}

	var out []field

	for _, f := range st.Fields.List {
		if len(f.Names) == 0 {
			out = append(out, field{name: typeName(f.Type), typ: f.Type, node: f})

			continue
		}

		for _, n := range f.Names {
			out = append(out, field{name: n.Name, typ: f.Type, node: f})
		}
	}

	return out
}

// derefType strips pointers and parentheses.
func derefType(e ast.Expr) ast.Expr {
	for {
		switch x := e.(type) {
		case *ast.StarExpr:
			e = x.X
		case *ast.ParenExpr:
			e = x.X
		default:
			return e
		}
	}
}

// isMemstore reports whether e is memstore.Store[...] or a pointer to it in
// file f, and returns the element type.
func isMemstore(f *ast.File, e ast.Expr) (ast.Expr, bool) {
	name := importName(f, modulePath+"/internal/memstore")

	switch x := derefType(e).(type) {
	case *ast.IndexExpr:
		if sel, ok := isPkgSel(x.X, name); ok && sel == "Store" {
			return x.Index, true
		}
	case *ast.IndexListExpr:
		if sel, ok := isPkgSel(x.X, name); ok && sel == "Store" && len(x.Indices) > 0 {
			return x.Indices[len(x.Indices)-1], true
		}
	}

	return nil, false
}

// syncKind names the concurrency type of a field type in file f: "mutex",
// "rwmutex", "syncmap", "once", "waitgroup", "cond", "pool", "atomic",
// "memstore", "chan", or "" for anything else. The keyed locks of
// internal/idempotency are a mutex.
func syncKind(f *ast.File, e ast.Expr) string {
	e = derefType(e)

	if _, ok := e.(*ast.ChanType); ok {
		return "chan"
	}

	if _, ok := isMemstore(f, e); ok {
		return "memstore"
	}

	if name, ok := isPkgSel(e, importName(f, "sync")); ok {
		return map[string]string{"Mutex": "mutex", "RWMutex": "rwmutex", "Map": "syncmap", "Once": "once",
			"WaitGroup": "waitgroup", "Cond": "cond", "Pool": "pool"}[name]
	}

	if name, ok := isPkgSel(e, importName(f, modulePath+"/internal/idempotency")); ok && name == "Keys" {
		return "mutex"
	}

	if _, ok := isPkgSel(derefType(genericBase(e)), importName(f, "sync/atomic")); ok {
		return "atomic"
	}

	return ""
}

// genericBase returns X of X[T] or X[T, U], else e.
func genericBase(e ast.Expr) ast.Expr {
	switch x := e.(type) {
	case *ast.IndexExpr:
		return x.X
	case *ast.IndexListExpr:
		return x.X
	}

	return e
}

// selectorChain unwinds a written expression (a.b[k].c, *a.b, a.b[i:j]) to
// its base identifier and the selector names after it, outermost last.
func selectorChain(e ast.Expr) (string, []string) {
	var names []string

	for {
		switch x := e.(type) {
		case *ast.Ident:
			slices.Reverse(names)

			return x.Name, names
		case *ast.SelectorExpr:
			names = append(names, x.Sel.Name)
			e = x.X
		case *ast.IndexExpr:
			e = x.X
		case *ast.IndexListExpr:
			e = x.X
		case *ast.SliceExpr:
			e = x.X
		case *ast.StarExpr:
			e = x.X
		case *ast.ParenExpr:
			e = x.X
		default:
			return "", nil
		}
	}
}

// writes returns the expressions a node writes: the left side of an
// assignment (not the identifiers := defines), the operand of ++ and --, and
// the first argument of delete and clear. A plain assignment of an
// identifier is reported with plain set, so callers can ignore rebinding a
// local.
func writes(n ast.Node) (out []ast.Expr, plain bool) {
	switch n := n.(type) {
	case *ast.AssignStmt:
		if n.Tok == token.DEFINE {
			return nil, false
		}

		return n.Lhs, n.Tok == token.ASSIGN
	case *ast.IncDecStmt:
		return []ast.Expr{n.X}, false
	case *ast.CallExpr:
		if id, ok := n.Fun.(*ast.Ident); ok && (id.Name == "delete" || id.Name == "clear") && len(n.Args) > 0 {
			return n.Args[:1], false
		}
	}

	return nil, false
}

// recvName returns the receiver identifier of a method, or "".
func recvName(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) == 0 || len(fn.Recv.List[0].Names) == 0 {
		return ""
	}

	return fn.Recv.List[0].Names[0].Name
}

// pkgFixtures parses every testdata/src/<rule>/**/*.go fixture, one package
// per directory, runs check over all of them at once and compares the
// positions it reports with the lines marked "// want". A fixture directory is checked as if it lived at the
// repo path in the "// archguard:path <dir>" first line of any of its files.
func pkgFixtures(t *testing.T, rule string, check func(pkgs []*goPkg) []site) {
	t.Helper()

	root := filepath.Join("testdata", "src", rule)
	fset := token.NewFileSet()
	byDir := map[string]map[string]*ast.File{}
	repoDir := map[string]string{}

	var want []string

	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") {
			return err
		}

		src, err := os.ReadFile(p)
		if err != nil {
			return err
		}

		f, err := parser.ParseFile(fset, p, src, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			return err
		}

		for i, line := range strings.Split(string(src), "\n") {
			if strings.HasSuffix(strings.TrimSpace(line), "// want") {
				want = append(want, p+":"+strconv.Itoa(i+1))
			}
		}

		dir := filepath.Dir(p)
		if byDir[dir] == nil {
			byDir[dir], repoDir[dir] = map[string]*ast.File{}, filepath.ToSlash(dir)
		}

		if first, _, _ := strings.Cut(string(src), "\n"); strings.HasPrefix(first, fixturePath) {
			repoDir[dir] = strings.TrimSpace(strings.TrimPrefix(first, fixturePath))
		}

		byDir[dir][p] = f

		return nil
	})
	if err != nil || len(byDir) == 0 {
		t.Fatalf("no %s fixtures: %v", rule, err)
	}

	var (
		got  []string
		pkgs []*goPkg
	)

	for _, dir := range slices.Sorted(maps.Keys(byDir)) {
		pkgs = append(pkgs, newGoPkg(fset, repoDir[dir], byDir[dir]))
	}

	for _, st := range check(pkgs) {
		got = append(got, st.pos)
	}

	slices.Sort(want)
	slices.Sort(got)
	got = slices.Compact(got)

	if len(want) == 0 || strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("flagged:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
