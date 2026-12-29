// Package driverscan reads driver interfaces, provider factories and provider
// mocks from source. coveragegen builds docs/coverage from it and
// interceptgen builds each provider package's intercepted API from it, so
// both agree on which factory field backs which service and which methods a
// mock has.
package driverscan

import (
	"bytes"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// ModulePath is the module the scanned sources belong to.
	ModulePath = "github.com/stackshy/cloudemu/v2"

	// ProviderStruct is the factory struct every provider package declares.
	ProviderStruct = "Provider"

	// mockType is the type every provider service package backs its service with.
	mockType = "Mock"

	// markerPrefix starts a method marker such as //cloudemu:operation lro.
	markerPrefix = "//cloudemu:"

	// primaryMarker marks the interface of a driver package that a mock
	// implements to back the service; the others are optional capabilities.
	primaryMarker = markerPrefix + "primary"
)

// Operation is one method of a driver interface. The JSON names are the
// docs/coverage schema.
type Operation struct {
	Name string `json:"name"`
	Doc  string `json:"doc,omitempty"`
}

// Interface is an exported interface of a driver package, with the methods
// of the interfaces it embeds flattened in.
type Interface struct {
	Name       string
	Doc        string
	Operations []Operation
	// Primary is set by a //cloudemu:primary line in the doc comment.
	Primary bool
}

// ParseDir parses the non-test Go files of dir, in file name order.
func ParseDir(fset *token.FileSet, dir string, mode parser.Mode) ([]*ast.File, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}

	var files []*ast.File

	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}

		f, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, mode)
		if err != nil {
			return nil, err
		}

		files = append(files, f)
	}

	return files, nil
}

// rawIface holds an interface type plus its doc before embed-flattening.
type rawIface struct {
	typ     *ast.InterfaceType
	doc     string
	primary bool
}

// ParseInterfaces returns every exported interface declared in a package dir,
// sorted by name, with embedded interfaces (exported or not, same package)
// flattened into a single operation list.
func ParseInterfaces(dir string) ([]Interface, error) {
	fset := token.NewFileSet()

	files, err := ParseDir(fset, dir, parser.ParseComments)
	if err != nil {
		return nil, err
	}

	all := map[string]rawIface{}

	for _, file := range files {
		collectRawInterfaces(file, all)
	}

	var out []Interface

	for name, raw := range all {
		if !ast.IsExported(name) {
			continue
		}

		out = append(out, Interface{
			Name:       name,
			Doc:        firstLine(raw.doc),
			Operations: flattenMethods(name, all, map[string]bool{}),
			Primary:    raw.primary,
		})
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out, nil
}

// NativeInterfaces returns the interfaces of the provider-native driver
// package next to a mock (<mockDir>/driver), or nil when there is none. AWS
// SSM keeps its Run Command and Documents families there because they have
// no portable shape.
func NativeInterfaces(mockDir string) ([]Interface, error) {
	driverDir := filepath.Join(mockDir, "driver")
	if _, err := os.Stat(driverDir); err != nil {
		return nil, nil //nolint:nilerr // no native driver package is the common case
	}

	return ParseInterfaces(driverDir)
}

func collectRawInterfaces(file *ast.File, all map[string]rawIface) {
	for _, decl := range file.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.TYPE {
			continue
		}

		for _, spec := range gd.Specs {
			ts, ok := spec.(*ast.TypeSpec)
			if !ok {
				continue
			}

			it, ok := ts.Type.(*ast.InterfaceType)
			if !ok {
				continue
			}

			all[ts.Name.Name] = rawIface{typ: it, doc: declDoc(gd, ts), primary: hasLine(declComments(gd, ts), primaryMarker)}
		}
	}
}

// flattenMethods returns the deduped, sorted operations of an interface,
// recursively pulling in methods from same-package embedded interfaces.
func flattenMethods(name string, all map[string]rawIface, seen map[string]bool) []Operation {
	if seen[name] {
		return nil
	}

	seen[name] = true

	raw, ok := all[name]
	if !ok {
		return nil
	}

	byName := map[string]Operation{}

	for _, field := range raw.typ.Methods.List {
		if len(field.Names) == 0 { // embedded interface
			if id, isIdent := field.Type.(*ast.Ident); isIdent {
				for _, op := range flattenMethods(id.Name, all, seen) {
					byName[op.Name] = op
				}
			}

			continue
		}

		for _, n := range field.Names {
			if n.IsExported() {
				byName[n.Name] = Operation{Name: n.Name, Doc: firstLine(commentText(field.Doc))}
			}
		}
	}

	ops := make([]Operation, 0, len(byName))
	for _, op := range byName {
		ops = append(ops, op)
	}

	sort.Slice(ops, func(i, j int) bool { return ops[i].Name < ops[j].Name })

	return ops
}

// Field is a named struct field whose type is a package-selector expression
// (`pkg.Type` or `*pkg.Type`).
type Field struct {
	Name     string
	PkgAlias string // the package's local name in the file
}

// StructFields returns the named fields of the top-level struct type typeName
// whose type is a package-selector expression, carrying the field name and
// that package's local alias.
func StructFields(file *ast.File, typeName string) []Field {
	var out []Field

	ast.Inspect(file, func(n ast.Node) bool {
		ts, ok := n.(*ast.TypeSpec)
		if !ok || ts.Name.Name != typeName {
			return true
		}

		st, ok := ts.Type.(*ast.StructType)
		if !ok {
			return false
		}

		for _, f := range st.Fields.List {
			alias := selectorPkg(f.Type)
			if alias == "" {
				continue
			}

			for _, n := range f.Names {
				out = append(out, Field{Name: n.Name, PkgAlias: alias})
			}
		}

		return false
	})

	return out
}

// EmbeddedPackages returns the local names of the packages whose interfaces the
// top-level interface typeName of file embeds, one per embedded interface.
func EmbeddedPackages(file *ast.File, typeName string) []string {
	var out []string

	ast.Inspect(file, func(n ast.Node) bool {
		ts, ok := n.(*ast.TypeSpec)
		if !ok || ts.Name.Name != typeName {
			return true
		}

		it, ok := ts.Type.(*ast.InterfaceType)
		if !ok {
			return false
		}

		for _, m := range it.Methods.List {
			if alias := selectorPkg(m.Type); alias != "" {
				out = append(out, alias)
			}
		}

		return false
	})

	return out
}

// selectorPkg extracts `pkg` from a `*pkg.Type` (provider-mock) or `pkg.Type`
// (driver-interface) field type, else "".
func selectorPkg(expr ast.Expr) string {
	if star, ok := expr.(*ast.StarExpr); ok {
		expr = star.X
	}

	sel, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return ""
	}

	id, ok := sel.X.(*ast.Ident)
	if !ok {
		return ""
	}

	return id.Name
}

// ImportAliases maps each import's local name to its path. An import without
// a name is keyed by the last path element, or the one before a major
// version element (/v2).
func ImportAliases(file *ast.File) map[string]string {
	out := map[string]string{}

	for _, imp := range file.Imports {
		path := strings.Trim(imp.Path.Value, `"`)

		var name string

		if imp.Name != nil {
			name = imp.Name.Name
		} else {
			elems := strings.Split(path, "/")
			name = elems[len(elems)-1]

			if len(elems) > 1 && isMajorVersion(name) {
				name = elems[len(elems)-2]
			}
		}

		out[name] = path
	}

	return out
}

// isMajorVersion reports whether a path element is a major version (v2).
func isMajorVersion(elem string) bool {
	if len(elem) < 2 || elem[0] != 'v' {
		return false
	}

	for _, r := range elem[1:] {
		if r < '0' || r > '9' {
			return false
		}
	}

	return true
}

// FindFunc returns the top-level, non-method function declaration named
// name, or nil.
func FindFunc(file *ast.File, name string) *ast.FuncDecl {
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if ok && fn.Recv == nil && fn.Name.Name == name {
			return fn
		}
	}

	return nil
}

// ConstructedFields returns the Provider fields the factory actually
// populates: keys set to a non-nil value in the `&Provider{...}` literal, or
// assigned via `p.<Field> = ...`. A field merely declared on the struct (OCI's
// nil service slots) is not counted, so the docs never claim an
// unimplemented service.
func ConstructedFields(file *ast.File) map[string]bool {
	out := map[string]bool{}

	ast.Inspect(file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.CompositeLit:
			collectLiteralFields(node, out)
		case *ast.AssignStmt:
			collectAssignedFields(node, out)
		}

		return true
	})

	return out
}

func collectLiteralFields(cl *ast.CompositeLit, out map[string]bool) {
	if id, ok := cl.Type.(*ast.Ident); !ok || id.Name != ProviderStruct {
		return
	}

	for _, elt := range cl.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}

		if key, ok := kv.Key.(*ast.Ident); ok && !isNilIdent(kv.Value) {
			out[key.Name] = true
		}
	}
}

func collectAssignedFields(as *ast.AssignStmt, out map[string]bool) {
	for i, lhs := range as.Lhs {
		sel, ok := lhs.(*ast.SelectorExpr)
		if !ok {
			continue
		}

		if _, ok := sel.X.(*ast.Ident); !ok {
			continue
		}

		if i < len(as.Rhs) && isNilIdent(as.Rhs[i]) {
			continue
		}

		out[sel.Sel.Name] = true
	}
}

func isNilIdent(expr ast.Expr) bool {
	id, ok := expr.(*ast.Ident)
	return ok && id.Name == "nil"
}

// ProviderMockDirsByField maps each Provider field name to the absolute
// directory of the concrete mock backing it, covering both factory field
// styles:
//   - a field typed *pkg.Mock in the struct literal (AWS/Azure/GCP), whose mock
//     package is the field type's import path; and
//   - a bare driver-interface field assigned pkg.New(...) in the constructor
//     (OCI's style), whose mock is only visible in the New() body.
//
// A mock may sit in another cloud's directory under providers/ (the AWS
// factory holds the OpenShift cluster manager). A field backed by a shared
// engine or a driver alias contributes nothing.
func ProviderMockDirsByField(root string, file *ast.File, aliases map[string]string) map[string]string {
	out := map[string]string{}
	marker := ModulePath + "/providers/"

	for _, field := range StructFields(file, ProviderStruct) {
		pkgPath, ok := aliases[field.PkgAlias]
		if !ok || !strings.Contains(pkgPath, marker) {
			continue
		}

		out[field.Name] = moduleDir(root, pkgPath)
	}

	for field, pkgPath := range constructorMockPkgs(file, aliases, marker) {
		if _, done := out[field]; done {
			continue
		}

		out[field] = moduleDir(root, pkgPath)
	}

	return out
}

// moduleDir is the directory under root of a package in this module.
func moduleDir(root, pkgPath string) string {
	return filepath.Join(root, strings.TrimPrefix(pkgPath, ModulePath+"/"))
}

// constructorMockPkgs scans the provider factory's New() for assignments of
// the form `p.Field = pkg.NewXxx(...)` and maps the field name to that
// constructor package's import path when it sits under marker. This surfaces
// the concrete mock behind a bare driver-interface field (OCI's style), which
// the struct type alone does not reveal.
func constructorMockPkgs(file *ast.File, aliases map[string]string, marker string) map[string]string {
	out := map[string]string{}

	fn := FindFunc(file, "New")
	if fn == nil || fn.Body == nil {
		return out
	}

	ast.Inspect(fn.Body, func(n ast.Node) bool {
		as, ok := n.(*ast.AssignStmt)
		if !ok {
			return true
		}

		for i, lhs := range as.Lhs {
			field := assignedFieldName(lhs)
			if field == "" || i >= len(as.Rhs) {
				continue
			}

			if pkgPath := constructorMockPkg(as.Rhs[i], aliases, marker); pkgPath != "" {
				out[field] = pkgPath
			}
		}

		return true
	})

	return out
}

// assignedFieldName returns the field name of a `p.Field` selector on the LHS
// of an assignment, else "".
func assignedFieldName(lhs ast.Expr) string {
	sel, ok := lhs.(*ast.SelectorExpr)
	if !ok {
		return ""
	}

	if _, ok := sel.X.(*ast.Ident); !ok {
		return ""
	}

	return sel.Sel.Name
}

// constructorMockPkg returns the import path of a `pkg.NewXxx(...)` call
// expression when that package sits under marker, else "".
func constructorMockPkg(expr ast.Expr, aliases map[string]string, marker string) string {
	call, ok := expr.(*ast.CallExpr)
	if !ok {
		return ""
	}

	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || !strings.HasPrefix(sel.Sel.Name, "New") {
		return ""
	}

	id, ok := sel.X.(*ast.Ident)
	if !ok {
		return ""
	}

	path, ok := aliases[id.Name]
	if !ok || !strings.Contains(path, marker) {
		return ""
	}

	return path
}

// Surface is a service and the operations of its primary driver interface:
// what a mock must cover to implement the service.
type Surface struct {
	Service    string
	Operations []Operation
}

// ResolveField maps a factory field's package to a service name, or "". A
// field typed as a driver interface directly (`svc.Bucket`, the OCI style)
// resolves by import path; a field typed as a provider mock (`*s3.Mock`)
// resolves by method set.
func ResolveField(root, prov, pkgPath string, surfaces []Surface) string {
	if svc, ok := DriverServiceName(pkgPath); ok {
		return svc
	}

	if !strings.Contains(pkgPath, "/providers/"+prov+"/") {
		return ""
	}

	return ImplementedService(moduleDir(root, pkgPath), surfaces)
}

// DriverServiceName maps ".../services/<svc>/driver" to <svc>.
func DriverServiceName(path string) (string, bool) {
	const marker = "/services/"

	i := strings.Index(path, marker)
	if i < 0 || !strings.HasSuffix(path, "/driver") {
		return "", false
	}

	rest := path[i+len(marker) : len(path)-len("/driver")]
	if strings.Contains(rest, "/") {
		return "", false
	}

	return rest, true
}

// ImplementedService returns the service whose primary interface the mock
// package actually implements: the one with the most operations fully covered
// by the mock's method set, the first in surfaces order on a tie. A package
// that merely consumes another service's driver (e.g. EKS emitting metrics)
// will not cover that service's full interface, so it is not misattributed.
func ImplementedService(mockDir string, surfaces []Surface) string {
	methods := MockMethods(mockDir)
	if len(methods) == 0 {
		return ""
	}

	provDir := filepath.Dir(mockDir)
	best, bestOps := "", 0

	for _, s := range surfaces {
		if len(s.Operations) == 0 || !Covers(methods, s.Operations) {
			continue
		}

		// A portable service with its own dedicated, name-matched provider mock
		// (providers/<prov>/<svc>) is implemented only by that mock. A different
		// mock that merely name-covers the same driver surface, e.g. the GKE
		// cluster mock (CreateCluster/GetCluster/…) covering the Dataproc cluster
		// interface, must not be misattributed to it.
		if dedicated := filepath.Join(provDir, s.Service); dedicated != mockDir && isDir(dedicated) {
			continue
		}

		if best == "" || len(s.Operations) > bestOps {
			best, bestOps = s.Service, len(s.Operations)
		}
	}

	return best
}

// Covers reports whether methods holds every operation in ops.
func Covers(methods map[string]bool, ops []Operation) bool {
	for _, op := range ops {
		if !methods[op.Name] {
			return false
		}
	}

	return true
}

// MockMethods collects the names of every method (func with a receiver)
// declared in a provider mock package.
func MockMethods(mockDir string) map[string]bool {
	files, err := ParseDir(token.NewFileSet(), mockDir, 0)
	if err != nil {
		return nil
	}

	out := map[string]bool{}

	for _, file := range files {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if ok && fn.Recv != nil && len(fn.Recv.List) > 0 {
				out[fn.Name.Name] = true
			}
		}
	}

	return out
}

// FirstParamIsContext reports whether fn's first parameter is the file's
// context.Context.
func FirstParamIsContext(file *ast.File, fn *ast.FuncDecl) bool {
	return firstParamIsContext(fn, ImportAliases(file))
}

func firstParamIsContext(fn *ast.FuncDecl, aliases map[string]string) bool {
	params := fn.Type.Params.List
	if len(params) == 0 {
		return false
	}

	sel, ok := params[0].Type.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Context" {
		return false
	}

	id, ok := sel.X.(*ast.Ident)

	return ok && aliases[id.Name] == "context"
}

// Param is one parameter of a method.
type Param struct {
	Name string // as declared: "" or "_" when the declaration names none
	Type string // source text; "...T" for a variadic parameter
}

// Method is an exported method of a package's Mock type, with its signature
// as source text.
type Method struct {
	Name     string
	PtrRecv  bool
	Params   []Param // the leading context included
	Results  []string
	Variadic bool
	CtxFirst bool
	File     string            // base name of the declaring file
	Imports  map[string]string // local name -> import path of every package the signature names
}

// MockMethodsWithSignatures returns the exported methods of the Mock type
// declared in dir, sorted by name.
func MockMethodsWithSignatures(dir string) ([]Method, error) {
	return mockMethods(dir, ast.IsExported)
}

// mockMethods returns the methods of the Mock type declared in dir whose name
// keep accepts, sorted by name.
func mockMethods(dir string, keep func(name string) bool) ([]Method, error) {
	fset := token.NewFileSet()

	files, err := ParseDir(fset, dir, 0)
	if err != nil {
		return nil, err
	}

	var out []Method

	for _, file := range files {
		aliases := ImportAliases(file)

		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || !keep(fn.Name.Name) {
				continue
			}

			recv, ptr := recvType(fn)
			if recv != mockType {
				continue
			}

			m, err := signature(fset, fn, aliases)
			if err != nil {
				return nil, err
			}

			m.PtrRecv = ptr
			m.CtxFirst = firstParamIsContext(fn, aliases)
			m.File = filepath.Base(fset.Position(fn.Pos()).Filename)
			out = append(out, m)
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out, nil
}

// signature renders fn's parameters and results.
func signature(fset *token.FileSet, fn *ast.FuncDecl, aliases map[string]string) (Method, error) {
	m := Method{Name: fn.Name.Name, Imports: map[string]string{}}

	for _, f := range fn.Type.Params.List {
		typ, err := typeText(fset, f.Type, aliases, m.Imports)
		if err != nil {
			return Method{}, err
		}

		if _, ok := f.Type.(*ast.Ellipsis); ok {
			m.Variadic = true
		}

		if len(f.Names) == 0 {
			m.Params = append(m.Params, Param{Type: typ})
		}

		for _, n := range f.Names {
			m.Params = append(m.Params, Param{Name: n.Name, Type: typ})
		}
	}

	if fn.Type.Results == nil {
		return m, nil
	}

	for _, f := range fn.Type.Results.List {
		typ, err := typeText(fset, f.Type, aliases, m.Imports)
		if err != nil {
			return Method{}, err
		}

		for range max(1, len(f.Names)) {
			m.Results = append(m.Results, typ)
		}
	}

	return m, nil
}

// typeText renders a type expression and records the imports it names.
func typeText(fset *token.FileSet, expr ast.Expr, aliases, imports map[string]string) (string, error) {
	ast.Inspect(expr, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if id, ok := sel.X.(*ast.Ident); ok {
				if path, ok := aliases[id.Name]; ok {
					imports[id.Name] = path
				}
			}
		}

		return true
	})

	var b bytes.Buffer
	if err := format.Node(&b, fset, expr); err != nil {
		return "", err
	}

	return b.String(), nil
}

// recvType returns the receiver's type name and whether it is a pointer, or
// "" for a function.
func recvType(fn *ast.FuncDecl) (name string, ptr bool) {
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return "", false
	}

	expr := fn.Recv.List[0].Type
	if star, ok := expr.(*ast.StarExpr); ok {
		expr, ptr = star.X, true
	}

	switch t := expr.(type) {
	case *ast.IndexExpr:
		expr = t.X
	case *ast.IndexListExpr:
		expr = t.X
	}

	if id, ok := expr.(*ast.Ident); ok {
		return id.Name, ptr
	}

	return "", false
}

// Marker is one //cloudemu:<kind> <arg> line in the doc comment of a method
// or of the Mock type, for example //cloudemu:operation lro or
// //cloudemu:nointercept <reason>.
type Marker struct {
	Recv   string // receiver type name, without the pointer
	Method string // "" for a marker on the type
	Kind   string
	Arg    string
	File   string // base name of the declaring file
	Line   int
}

// MethodMarkers returns the markers on the methods declared in dir, in file
// and line order.
func MethodMarkers(dir string) ([]Marker, error) {
	fset := token.NewFileSet()

	files, err := ParseDir(fset, dir, parser.ParseComments)
	if err != nil {
		return nil, err
	}

	var out []Marker

	for _, file := range files {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Doc == nil {
				continue
			}

			recv, _ := recvType(fn)
			if recv == "" {
				continue
			}

			out = append(out, markers(fset, fn.Doc, recv, fn.Name.Name)...)
		}
	}

	return out, nil
}

// MarkerOperation is the //cloudemu:operation <kind> marker kind. It makes the
// interceptor chain record an operation of that codec family for every call of
// the method that succeeds.
const MarkerOperation = "operation"

// OperationMarkers returns the //cloudemu:operation markers on the methods of
// dir, in file and line order.
func OperationMarkers(dir string) ([]Marker, error) { return markersOfKind(dir, MarkerOperation) }

// MarkerName is the //cloudemu:name <operation> marker kind. It makes the
// interceptor chain see a call of the method as one of that other operation.
const MarkerName = "name"

// NameMarkers returns the //cloudemu:name markers on the methods of dir, in file
// and line order.
func NameMarkers(dir string) ([]Marker, error) { return markersOfKind(dir, MarkerName) }

func markersOfKind(dir, kind string) ([]Marker, error) {
	all, err := MethodMarkers(dir)
	if err != nil {
		return nil, err
	}

	return slices.DeleteFunc(all, func(mk Marker) bool { return mk.Kind != kind }), nil
}

// DescribeName is the name of the Mock method that describes the operation of
// the marked method: CreateInstance has createInstanceOperation.
func DescribeName(method string) string {
	first, size := utf8.DecodeRuneInString(method)

	return string(unicode.ToLower(first)) + method[size:] + "Operation"
}

// DescribeMethod returns the method that describes the operation of the
// marked Mock method of dir; ok is false when there is none.
func DescribeMethod(dir, method string) (m Method, ok bool, err error) {
	name := DescribeName(method)

	found, err := mockMethods(dir, func(n string) bool { return n == name })
	if err != nil || len(found) == 0 {
		return Method{}, false, err
	}

	return found[0], true, nil
}

func declDoc(gd *ast.GenDecl, ts *ast.TypeSpec) string {
	return commentText(declComments(gd, ts))
}

// declComments is a type's doc comment: its own, or its declaration's.
func declComments(gd *ast.GenDecl, ts *ast.TypeSpec) *ast.CommentGroup {
	if ts.Doc != nil {
		return ts.Doc
	}

	return gd.Doc
}

// hasLine reports whether a comment group holds the line exactly.
func hasLine(cg *ast.CommentGroup, line string) bool {
	if cg == nil {
		return false
	}

	for _, c := range cg.List {
		if strings.TrimSpace(c.Text) == line {
			return true
		}
	}

	return false
}

func commentText(cg *ast.CommentGroup) string {
	if cg == nil {
		return ""
	}

	return strings.TrimSpace(cg.Text())
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}

	return strings.TrimSpace(s)
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
