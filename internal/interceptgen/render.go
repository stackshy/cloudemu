package main

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/driverscan"
)

const (
	contextPath   = "context"
	configPath    = driverscan.ModulePath + "/config"
	interceptPath = driverscan.ModulePath + "/features/intercept"

	// markerNoIntercept keeps a method, or with a marker on Mock the whole
	// package, off the chain; its argument is the reason.
	markerNoIntercept = "nointercept"

	// recv is the receiver name of every generated method.
	recv = "a"

	errorType = "error"

	maxResults        = 4 // Call3: three values and an error
	maxNoErrorResults = 2 // Call2N: two values
)

var (
	errSubClient      = errors.New("returns a sub-client the chain cannot wrap")
	errArity          = errors.New("result list has no intercept helper")
	errNoReason       = errors.New("//cloudemu:nointercept needs a reason")
	errDeclared       = errors.New("already declared in the package")
	errUnknownPackage = errors.New("names a package the declaring file does not import")
)

// excludedMethod reports the Mock methods that are lifecycle plumbing, not
// driver calls, so they are never wrapped whatever their signature.
func excludedMethod(name string) bool {
	switch name {
	case "Snapshot", "Restore", "Close", "Tick", "Generation":
		return true
	}

	return false
}

// generate returns the intercept_gen.go source for one package, or nil when
// its Mock is marked //cloudemu:nointercept. A method or package the chain
// would silently miss is an error.
func generate(t target) ([]byte, error) {
	methods, err := interceptable(t.dir)
	if err != nil {
		return nil, err
	}

	if err = checkCoverage(t.dir, len(methods)); err != nil || len(methods) == 0 {
		return nil, err
	}

	pkg, err := loadPackage(t.dir)
	if err != nil {
		return nil, err
	}

	for _, name := range []string{"API", "NewAPI"} {
		if pkg.scope[name] {
			return nil, fmt.Errorf("%s: %s %w", t.dir, name, errDeclared)
		}
	}

	idx := &typeIndex{root: moduleRoot(t.dir), scopes: map[string]*typeScope{}}

	for _, m := range methods {
		if err := checkSubClient(idx, t.dir, &m); err != nil {
			return nil, err
		}
	}

	return render(pkg, t.service, methods)
}

// interceptable returns the exported ctx-first Mock methods of dir that are
// neither plumbing nor marked //cloudemu:nointercept, sorted by name.
func interceptable(dir string) ([]driverscan.Method, error) {
	methods, err := driverscan.MockMethodsWithSignatures(dir)
	if err != nil {
		return nil, err
	}

	skip, err := noIntercept(dir)
	if err != nil {
		return nil, err
	}

	var out []driverscan.Method

	for _, m := range methods {
		if m.CtxFirst && !excludedMethod(m.Name) && !skip[m.Name] {
			out = append(out, m)
		}
	}

	return out, nil
}

// noIntercept returns the Mock methods marked //cloudemu:nointercept. The
// marker must say why.
func noIntercept(dir string) (map[string]bool, error) {
	markers, err := driverscan.MethodMarkers(dir)
	if err != nil {
		return nil, err
	}

	out := map[string]bool{}

	for _, mk := range markers {
		if mk.Recv != "Mock" || mk.Kind != markerNoIntercept {
			continue
		}

		if mk.Arg == "" {
			return nil, fmt.Errorf("%s:%d: Mock.%s: %w", filepath.Join(dir, mk.File), mk.Line, mk.Method, errNoReason)
		}

		out[mk.Method] = true
	}

	return out, nil
}

// pkgInfo is what rendering needs to know about the target package.
type pkgInfo struct {
	name  string
	scope map[string]bool // package-level identifiers, test files included
}

// loadPackage reads the package name and its package-level identifiers. The
// generated file is skipped, so regenerating never sees its own API.
func loadPackage(dir string) (pkgInfo, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return pkgInfo{}, err
	}

	info := pkgInfo{scope: map[string]bool{}}
	fset := token.NewFileSet()

	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || name == genFile {
			continue
		}

		f, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, parser.SkipObjectResolution)
		if err != nil {
			return pkgInfo{}, err
		}

		if strings.HasSuffix(f.Name.Name, "_test") {
			continue
		}

		if !strings.HasSuffix(name, "_test.go") {
			info.name = f.Name.Name
		}

		addScope(f, info.scope)
	}

	return info, nil
}

func addScope(f *ast.File, scope map[string]bool) {
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Recv == nil {
				scope[d.Name.Name] = true
			}
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					scope[s.Name.Name] = true
				case *ast.ValueSpec:
					for _, n := range s.Names {
						scope[n.Name] = true
					}
				}
			}
		}
	}
}

// helper picks the intercept function for a result list.
func helper(results []string) (string, error) {
	n := len(results)

	if n > 0 && results[n-1] == errorType {
		if n > maxResults {
			return "", errArity
		}

		return [...]string{"", "CallE", "Call1", "Call2", "Call3"}[n], nil
	}

	if n > maxNoErrorResults {
		return "", errArity
	}

	return [...]string{"Call0", "Call1N", "Call2N"}[n], nil
}

// importSet gives every package the generated file names one local name.
type importSet struct {
	byPath map[string]string
	taken  map[string]bool
}

func newImportSet(scope map[string]bool) *importSet {
	s := &importSet{byPath: map[string]string{}, taken: map[string]bool{}}
	for name := range scope {
		s.taken[name] = true
	}

	for _, p := range []struct{ path, name string }{
		{contextPath, "context"}, {configPath, "config"}, {interceptPath, "intercept"},
	} {
		s.add(p.path, p.name)
	}

	return s
}

// add returns the local name of path, giving it want or want<N> when want
// is taken by a package-level identifier or another import.
func (s *importSet) add(path, want string) string {
	if name, ok := s.byPath[path]; ok {
		return name
	}

	name := want
	for i := 2; s.taken[name]; i++ {
		name = want + strconv.Itoa(i)
	}

	s.byPath[path], s.taken[name] = name, true

	return name
}

func (s *importSet) source() string {
	var std, other []string

	for _, path := range sortedPaths(s.byPath) {
		line := strconv.Quote(path)
		if name := s.byPath[path]; name != defaultName(path) {
			line = name + " " + line
		}

		if first, _, _ := strings.Cut(path, "/"); strings.Contains(first, ".") {
			other = append(other, line)
		} else {
			std = append(std, line)
		}
	}

	var b strings.Builder

	b.WriteString("import (\n")

	for _, l := range std {
		b.WriteString("\t" + l + "\n")
	}

	if len(std) > 0 && len(other) > 0 {
		b.WriteString("\n")
	}

	for _, l := range other {
		b.WriteString("\t" + l + "\n")
	}

	b.WriteString(")\n")

	return b.String()
}

// defaultName is the name an import without a local name is known by, the
// same rule driverscan.ImportAliases uses.
func defaultName(path string) string {
	spec := &ast.ImportSpec{Path: &ast.BasicLit{Kind: token.STRING, Value: strconv.Quote(path)}}

	var name string

	for n := range driverscan.ImportAliases(&ast.File{Imports: []*ast.ImportSpec{spec}}) {
		name = n
	}

	return name
}

// method is one Mock method ready to render: every type rewritten to the
// generated file's import names, every parameter given a usable name.
type method struct {
	name    string
	params  []param // without the leading context
	results []string
	helper  string
}

type param struct {
	name, key, typ string
	variadic       bool
}

func render(pkg pkgInfo, service string, methods []driverscan.Method) ([]byte, error) {
	imports := newImportSet(pkg.scope)

	prepared := make([]method, 0, len(methods))

	for _, m := range methods {
		pm, err := prepare(&m, imports)
		if err != nil {
			return nil, err
		}

		prepared = append(prepared, pm)
	}

	// Parameter names come last: they must not hide an import or a
	// package-level name the method body uses.
	var body bytes.Buffer

	for _, pm := range prepared {
		nameParams(&pm, imports.taken)
		writeMethod(&body, &pm, service, imports)
	}

	var out bytes.Buffer

	fmt.Fprintf(&out, "%s\n\npackage %s\n\n%s\n", header, pkg.name, imports.source())
	fmt.Fprintf(&out, `// API is Mock with every exported ctx-first method sent through the
// provider's interceptor chain. A call one Mock method makes to another stays
// on Mock.
type API struct {
	*Mock
	chain  *%[1]s.Chain
	native string
}

// NewAPI wraps m. With a nil chain every call goes straight to m. native is
// the label of the factory field m backs, such as "s3" or "queuestorage".
func NewAPI(m *Mock, chain *%[1]s.Chain, native string) *API {
	return &API{Mock: m, chain: chain, native: native}
}
`, imports.byPath[interceptPath])

	out.Write(body.Bytes())

	src, err := format.Source(out.Bytes())
	if err != nil {
		return nil, fmt.Errorf("%s: format generated source: %w", pkg.name, err)
	}

	return src, nil
}

// prepare rewrites a method's types to the generated file's import names.
func prepare(m *driverscan.Method, imports *importSet) (method, error) {
	h, err := helper(m.Results)
	if err != nil {
		return method{}, fmt.Errorf("%s Mock.%s (%s): %w", m.File, m.Name, strings.Join(m.Results, ", "), err)
	}

	pm := method{name: m.Name, helper: h}

	for i, p := range m.Params[1:] {
		typ, variadic := strings.CutPrefix(p.Type, "...")

		text, err := rewriteType(typ, m.Imports, imports)
		if err != nil {
			return method{}, fmt.Errorf("%s Mock.%s parameter %d: %w", m.File, m.Name, i+1, err)
		}

		pm.params = append(pm.params, param{name: p.Name, typ: text, variadic: variadic})
	}

	for _, r := range m.Results {
		text, err := rewriteType(r, m.Imports, imports)
		if err != nil {
			return method{}, fmt.Errorf("%s Mock.%s result: %w", m.File, m.Name, err)
		}

		pm.results = append(pm.results, text)
	}

	return pm, nil
}

// rewriteType parses a type written with the declaring file's import names
// and prints it with the generated file's.
func rewriteType(text string, local map[string]string, imports *importSet) (string, error) {
	expr, err := parser.ParseExpr(text)
	if err != nil {
		return "", fmt.Errorf("parse %q: %w", text, err)
	}

	var bad error

	ast.Inspect(expr, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}

		id, ok := sel.X.(*ast.Ident)
		if !ok {
			return true
		}

		path, ok := local[id.Name]
		if !ok {
			bad = fmt.Errorf("%s in %q %w", id.Name, text, errUnknownPackage)

			return false
		}

		id.Name = imports.add(path, id.Name)

		return false
	})

	if bad != nil {
		return "", bad
	}

	var b bytes.Buffer
	if err := format.Node(&b, token.NewFileSet(), expr); err != nil {
		return "", err
	}

	return b.String(), nil
}

// nameParams gives each parameter a name the body can use: unnamed, blank
// and clashing names become argN. The Args key keeps the declared name.
func nameParams(pm *method, taken map[string]bool) {
	used := map[string]bool{recv: true, "ctx": true}

	for i := range pm.params {
		p := &pm.params[i]
		declared := p.name

		if declared == "" || declared == "_" || taken[declared] || used[declared] {
			p.name = "arg" + strconv.Itoa(i+1)
			for n := i + 2; taken[p.name] || used[p.name]; n++ {
				p.name = "arg" + strconv.Itoa(n)
			}
		}

		p.key = declared
		if declared == "" || declared == "_" {
			p.key = p.name
		}

		used[p.name] = true
	}
}

func writeMethod(b *bytes.Buffer, pm *method, service string, imports *importSet) {
	ctxPkg := imports.byPath[contextPath]

	sig := make([]string, 0, len(pm.params)+1)
	call := make([]string, 0, len(pm.params)+1)
	args := make([]string, 0, len(pm.params))

	sig = append(sig, "ctx "+ctxPkg+".Context")
	call = append(call, "ctx")

	for _, p := range pm.params {
		typ, pass := p.typ, p.name
		if p.variadic {
			typ, pass = "..."+typ, p.name+"..."
		}

		sig = append(sig, p.name+" "+typ)
		call = append(call, pass)
		args = append(args, strconv.Quote(p.key)+": "+p.name)
	}

	results := resultList(pm.results)
	inner := fmt.Sprintf("%s.Mock.%s(%s)", recv, pm.name, strings.Join(call, ", "))

	fmt.Fprintf(b, "\nfunc (%s *API) %s(%s)%s {\n", recv, pm.name, strings.Join(sig, ", "), results)

	ret := "return "
	if len(pm.results) == 0 {
		ret = ""
	}

	fmt.Fprintf(b, "\tif %s.chain == nil {\n\t\t%s%s\n", recv, ret, inner)

	if ret == "" {
		b.WriteString("\n\t\treturn\n")
	}

	b.WriteString("\t}\n\n")

	argsFn := "nil"
	if len(args) > 0 {
		argsFn = fmt.Sprintf("func() map[string]any { return map[string]any{%s} }", strings.Join(args, ", "))
	}

	canFail := ""
	if n := len(pm.results); n > 0 && pm.results[n-1] == errorType {
		canFail = ", CanFail: true"
	}

	fmt.Fprintf(b, "\t%s%s.%s(ctx, %s.chain, %s.Op{Service: %q, Native: %s.native, Operation: %q%s},\n",
		ret, imports.byPath[interceptPath], pm.helper, recv, imports.byPath[configPath], service, recv, pm.name, canFail)
	fmt.Fprintf(b, "\t\t%s,\n", argsFn)
	fmt.Fprintf(b, "\t\tfunc(ctx %s.Context)%s { %s%s })\n}\n", ctxPkg, results, ret, inner)
}

func resultList(results []string) string {
	switch len(results) {
	case 0:
		return ""
	case 1:
		return " " + results[0]
	}

	return " (" + strings.Join(results, ", ") + ")"
}

// typeIndex answers whether a named type has ctx-first methods, reading
// package sources on demand.
type typeIndex struct {
	root   string                // module root, for import paths of this module
	scopes map[string]*typeScope // by package directory
}

type typeScope struct {
	decls     map[string]typeDecl
	ctxMethod map[string]bool // type name -> has an exported ctx-first method
}

type typeDecl struct {
	expr    ast.Expr
	imports map[string]string
}

// typeRef is a named type: the directory of its package and its name.
type typeRef struct{ dir, name string }

func (x *typeIndex) scope(dir string) *typeScope {
	if s, ok := x.scopes[dir]; ok {
		return s
	}

	s := &typeScope{decls: map[string]typeDecl{}, ctxMethod: map[string]bool{}}
	x.scopes[dir] = s

	files, err := driverscan.ParseDir(token.NewFileSet(), dir, parser.SkipObjectResolution)
	if err != nil {
		return s // not Go source in this module: nothing to wrap
	}

	for _, f := range files {
		s.addFile(f)
	}

	return s
}

func (s *typeScope) addFile(f *ast.File) {
	imports := driverscan.ImportAliases(f)

	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				if ts, ok := spec.(*ast.TypeSpec); ok {
					s.decls[ts.Name.Name] = typeDecl{expr: ts.Type, imports: imports}
				}
			}
		case *ast.FuncDecl:
			if name := recvName(d); name != "" && d.Name.IsExported() && driverscan.FirstParamIsContext(f, d) {
				s.ctxMethod[name] = true
			}
		}
	}
}

func recvName(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return ""
	}

	expr := fn.Recv.List[0].Type
	if star, ok := expr.(*ast.StarExpr); ok {
		expr = star.X
	}

	switch t := expr.(type) {
	case *ast.IndexExpr:
		expr = t.X
	case *ast.IndexListExpr:
		expr = t.X
	}

	if id, ok := expr.(*ast.Ident); ok {
		return id.Name
	}

	return ""
}

// hasCtxMethods reports whether the named type, through its own methods,
// its interface methods or its embedded fields, has a ctx-first method.
func (x *typeIndex) hasCtxMethods(ref typeRef, seen map[typeRef]bool) bool {
	if seen[ref] {
		return false
	}

	seen[ref] = true

	s := x.scope(ref.dir)
	if s.ctxMethod[ref.name] {
		return true
	}

	decl, ok := s.decls[ref.name]
	if !ok {
		return false
	}

	switch t := decl.expr.(type) {
	case *ast.InterfaceType:
		return x.interfaceHasCtxMethods(t, ref.dir, decl.imports, seen)
	case *ast.StructType:
		for _, f := range t.Fields.List {
			if len(f.Names) == 0 && x.anyCtxMethods(x.refs(f.Type, ref.dir, decl.imports), seen) {
				return true
			}
		}

		return false
	default:
		return x.anyCtxMethods(x.refs(t, ref.dir, decl.imports), seen)
	}
}

// interfaceHasCtxMethods reports whether an interface declares, or embeds
// one that declares, an exported ctx-first method.
func (x *typeIndex) interfaceHasCtxMethods(t *ast.InterfaceType, dir string, imports map[string]string,
	seen map[typeRef]bool,
) bool {
	for _, f := range t.Methods.List {
		fn, isMethod := f.Type.(*ast.FuncType)

		switch {
		case !isMethod:
			if x.anyCtxMethods(x.refs(f.Type, dir, imports), seen) {
				return true
			}
		case len(f.Names) > 0 && f.Names[0].IsExported() && funcTakesContext(fn, imports):
			return true
		}
	}

	return false
}

func (x *typeIndex) anyCtxMethods(list []typeRef, seen map[typeRef]bool) bool {
	for _, r := range list {
		if x.hasCtxMethods(r, seen) {
			return true
		}
	}

	return false
}

func funcTakesContext(fn *ast.FuncType, imports map[string]string) bool {
	if fn.Params == nil || len(fn.Params.List) == 0 {
		return false
	}

	sel, ok := fn.Params.List[0].Type.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Context" {
		return false
	}

	id, ok := sel.X.(*ast.Ident)

	return ok && imports[id.Name] == contextPath
}

// refs lists the named types of this module a type expression holds: behind
// pointers, in slices, arrays, maps and channels, and as generic bases.
func (x *typeIndex) refs(expr ast.Expr, dir string, imports map[string]string) []typeRef {
	if ref, ok := x.named(expr, dir, imports); ok {
		return []typeRef{ref}
	}

	var out []typeRef

	for _, inner := range elemTypes(expr) {
		out = append(out, x.refs(inner, dir, imports)...)
	}

	return out
}

// named resolves a type name, local or of a package in this module.
func (x *typeIndex) named(expr ast.Expr, dir string, imports map[string]string) (typeRef, bool) {
	switch t := expr.(type) {
	case *ast.Ident:
		return typeRef{dir: dir, name: t.Name}, !isPredeclared(t.Name)
	case *ast.SelectorExpr:
		id, ok := t.X.(*ast.Ident)
		if !ok {
			return typeRef{}, false
		}

		rest, ok := strings.CutPrefix(imports[id.Name], driverscan.ModulePath+"/")

		return typeRef{dir: filepath.Join(x.root, filepath.FromSlash(rest)), name: t.Sel.Name}, ok
	}

	return typeRef{}, false
}

// elemTypes returns the types a composite type expression is built from.
func elemTypes(expr ast.Expr) []ast.Expr {
	switch t := expr.(type) {
	case *ast.StarExpr:
		return []ast.Expr{t.X}
	case *ast.ArrayType:
		return []ast.Expr{t.Elt}
	case *ast.MapType:
		return []ast.Expr{t.Key, t.Value}
	case *ast.ChanType:
		return []ast.Expr{t.Value}
	case *ast.IndexExpr:
		return []ast.Expr{t.X}
	case *ast.IndexListExpr:
		return []ast.Expr{t.X}
	}

	return nil
}

func isPredeclared(name string) bool {
	switch name {
	case "any", "bool", "byte", "comparable", "complex64", "complex128", "error", "float32", "float64",
		"int", "int8", "int16", "int32", "int64", "rune", "string",
		"uint", "uint8", "uint16", "uint32", "uint64", "uintptr":
		return true
	}

	return false
}

// moduleRoot walks up from dir to the directory holding go.mod.
func moduleRoot(dir string) string {
	for d := dir; ; {
		if _, err := os.Stat(filepath.Join(d, "go.mod")); err == nil {
			return d
		}

		parent := filepath.Dir(d)
		if parent == d {
			return dir
		}

		d = parent
	}
}

// checkSubClient fails when a method returns a value whose type has
// ctx-first methods: calls on it would bypass the chain.
func checkSubClient(x *typeIndex, dir string, m *driverscan.Method) error {
	for _, r := range m.Results {
		expr, err := parser.ParseExpr(r)
		if err != nil {
			return fmt.Errorf("%s Mock.%s: parse %q: %w", m.File, m.Name, r, err)
		}

		for _, ref := range x.refs(expr, dir, m.Imports) {
			if x.hasCtxMethods(ref, map[typeRef]bool{}) {
				return fmt.Errorf("%s: Mock.%s %w (%s has ctx-first methods); "+
					"flatten them into Mock methods or mark Mock.%s //cloudemu:nointercept <reason>",
					filepath.Join(dir, m.File), m.Name, errSubClient, r, m.Name)
			}
		}
	}

	return nil
}
