package archguard

import (
	"go/ast"
	"go/token"
	"go/types"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const serverPath = modulePath + "/server"

// serverTypes type-checks packages under server/, and under the extra roots a
// guard names. Every other import is an empty package and type errors are
// ignored: rule (b) needs only the types built from server.Handler, and those
// are all declared under server/.
type serverTypes struct {
	src  *source
	dirs map[string][]string // package directory -> non-test files
	pkgs map[string]*types.Package
}

func newServerTypes(s *source, extra ...string) *serverTypes {
	st := &serverTypes{src: s, dirs: map[string][]string{}, pkgs: map[string]*types.Package{}}

	for _, rel := range prodFiles(s.files, append([]string{"server/"}, extra...)) {
		st.dirs[path.Dir(rel)] = append(st.dirs[path.Dir(rel)], rel)
	}

	return st
}

// Import implements types.Importer.
func (st *serverTypes) Import(importPath string) (*types.Package, error) {
	if p, ok := st.pkgs[importPath]; ok {
		return p, nil
	}

	dir := strings.TrimPrefix(importPath, modulePath+"/")

	if len(st.dirs[dir]) == 0 {
		p := types.NewPackage(importPath, path.Base(importPath))
		p.MarkComplete()
		st.pkgs[importPath] = p

		return p, nil
	}

	files, err := st.parse(dir)
	if err != nil {
		return nil, err
	}

	p := st.check(st.src.fset, importPath, files, nil)
	st.pkgs[importPath] = p

	return p, nil
}

func (st *serverTypes) parse(dir string) (map[string]*ast.File, error) {
	files := map[string]*ast.File{}

	for _, rel := range st.dirs[dir] {
		f, err := st.src.parse(rel)
		if err != nil {
			return nil, err
		}

		files[rel] = f
	}

	return files, nil
}

// check type-checks one package. Function bodies are checked only when info
// is wanted.
func (st *serverTypes) check(fset *token.FileSet, importPath string, files map[string]*ast.File, info *types.Info) *types.Package {
	list := make([]*ast.File, 0, len(files))
	for _, rel := range slices.Sorted(maps.Keys(files)) {
		list = append(list, files[rel])
	}

	conf := types.Config{Importer: st, IgnoreFuncBodies: info == nil, Error: func(error) {}}
	p, _ := conf.Check(importPath, fset, list, info) // what the empty packages leave unresolved is an error

	return p
}

// handlerReaches returns the rule (b) sites of the server packages of rels,
// package server itself excepted: it owns the list.
func handlerReaches(t *testing.T, st *serverTypes, rels []string) []site {
	t.Helper()

	dirs := map[string]bool{}
	for _, rel := range rels {
		dirs[path.Dir(rel)] = true
	}

	delete(dirs, "server")

	var out []site

	for _, dir := range slices.Sorted(maps.Keys(dirs)) {
		files, err := st.parse(dir)
		if err != nil {
			t.Fatal(err)
		}

		out = append(out, st.reaches(st.src.fset, modulePath+"/"+dir, files)...)
	}

	return out
}

// reaches returns a site for every place in the package that gets at the
// handler behind an element of a handler list:
//   - a type assertion or type switch on an element, directly, through
//     any(h) or through a variable;
//   - the same on an element of a []H in a function generic over H, the body
//     of a collector;
//   - a call or return that hands an element on, where it can no longer be
//     followed;
//   - a call that hands the list to a type parameter or another interface, so
//     each new caller of a generic collector is a site, not only its body.
//
// The type decides what a handler list is, so it does not matter whether it
// is a parameter, a variadic, a call result, a field, or a copy or part of
// another list. A single server.Handler is no list: a gate may ask the
// handler that serves its own request for an optional interface.
func (st *serverTypes) reaches(fset *token.FileSet, importPath string, files map[string]*ast.File) []site {
	info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Uses: map[*ast.Ident]types.Object{},
		Defs: map[*ast.Ident]types.Object{}}
	st.check(fset, importPath, files, info)

	var out []site

	for _, rel := range slices.Sorted(maps.Keys(files)) {
		for _, d := range files[rel].Decls {
			lists, collector := newReachScan(info, d, nil), newReachScan(info, d, genericElems(info, d))

			ast.Inspect(d, func(n ast.Node) bool {
				if n != nil && (lists.isReach(n) || collector.isAssertion(n)) {
					p := fset.Position(n.Pos())
					out = append(out, site{key: declKey(rel, d), pos: p.Filename + ":" + strconv.Itoa(p.Line)})
				}

				return true
			})
		}
	}

	return out
}

// reachScan follows the elements of handler lists through one declaration.
type reachScan struct {
	info    *types.Info
	generic map[types.Type]bool   // type parameters to treat as server.Handler
	elems   map[types.Object]bool // the variables that hold an element
}

func newReachScan(info *types.Info, d ast.Decl, generic map[types.Type]bool) *reachScan {
	s := &reachScan{info: info, generic: generic, elems: map[types.Object]bool{}}

	for n := -1; n != len(s.elems); { // an element may pass through several variables
		n = len(s.elems)

		ast.Inspect(d, func(n ast.Node) bool {
			s.follow(n)

			return true
		})
	}

	return s
}

// genericElems returns the type parameters H the function d takes a []H of.
func genericElems(info *types.Info, d ast.Decl) map[types.Type]bool {
	out := map[types.Type]bool{}

	fn, ok := d.(*ast.FuncDecl)
	if !ok {
		return out
	}

	for _, field := range fn.Type.Params.List {
		for _, name := range field.Names {
			param := info.Defs[name]
			if param == nil {
				continue
			}

			if list, isList := param.Type().Underlying().(*types.Slice); isList {
				if tp, isParam := list.Elem().(*types.TypeParam); isParam {
					out[tp] = true
				}
			}
		}
	}

	return out
}

// follow records the variables n puts an element into: a range value, an
// assignment, a declaration, or the parameter of a function literal passed
// along with a list (slices.IndexFunc(hs, func(h server.Handler) bool ...)).
func (s *reachScan) follow(n ast.Node) {
	switch x := n.(type) {
	case *ast.RangeStmt:
		if s.isList(x.X) {
			s.mark(x.Value)
		}
	case *ast.AssignStmt:
		for i := range x.Rhs {
			if len(x.Lhs) == len(x.Rhs) && s.isElem(x.Rhs[i]) {
				s.mark(x.Lhs[i])
			}
		}
	case *ast.ValueSpec:
		for i, v := range x.Values {
			if len(x.Names) == len(x.Values) && s.isElem(v) {
				s.mark(x.Names[i])
			}
		}
	case *ast.CallExpr:
		if slices.ContainsFunc(x.Args, s.isList) {
			s.markLiteralParams(x.Args)
		}
	}
}

func (s *reachScan) mark(e ast.Expr) {
	id, ok := e.(*ast.Ident)
	if !ok {
		return
	}

	obj := s.info.Defs[id]
	if obj == nil {
		obj = s.info.Uses[id]
	}

	if obj != nil {
		s.elems[obj] = true
	}
}

func (s *reachScan) markLiteralParams(args []ast.Expr) {
	for _, arg := range args {
		lit, ok := arg.(*ast.FuncLit)
		if !ok {
			continue
		}

		for _, field := range lit.Type.Params.List {
			for _, name := range field.Names {
				if obj := s.info.Defs[name]; obj != nil && s.isHandler(obj.Type()) {
					s.elems[obj] = true
				}
			}
		}
	}
}

// isHandler reports whether t is server.Handler or the H of a []H parameter.
func (s *reachScan) isHandler(t types.Type) bool {
	if s.generic[t] {
		return true
	}

	n, ok := types.Unalias(t).(*types.Named)

	return ok && n.Obj().Name() == "Handler" && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == serverPath
}

// isListType reports whether t is a slice, array, map or channel of
// handlers, a pointer to one, or a list of them.
func (s *reachScan) isListType(t types.Type) bool {
	seen := map[types.Type]bool{} // a type may contain itself

	for t != nil && !seen[t] {
		seen[t] = true

		list, ok := t.Underlying().(interface{ Elem() types.Type })
		if !ok {
			return false
		}

		if t = list.Elem(); s.isHandler(t) {
			return true
		}
	}

	return false
}

func (s *reachScan) isList(e ast.Expr) bool { return s.isListType(s.info.TypeOf(e)) }

// isElem reports whether e is an element of a handler list: an index of one,
// a receive from one, or a variable that holds one. A lookup in a map is not:
// a router picks the handler of a request by name that way.
func (s *reachScan) isElem(e ast.Expr) bool {
	switch x := s.unconverted(e).(type) {
	case *ast.Ident:
		return s.elems[s.info.Uses[x]]
	case *ast.IndexExpr:
		return s.isList(x.X) && s.isHandler(s.info.TypeOf(x)) && !isMap(s.info.TypeOf(x.X))
	case *ast.UnaryExpr:
		return x.Op == token.ARROW && s.isList(x.X)
	default:
		return false
	}
}

func isMap(t types.Type) bool {
	_, ok := t.Underlying().(*types.Map)

	return ok
}

// unconverted strips parentheses and conversions such as any(h) from e.
func (s *reachScan) unconverted(e ast.Expr) ast.Expr {
	for {
		e = ast.Unparen(e)

		call, ok := e.(*ast.CallExpr)
		if !ok || len(call.Args) != 1 || !s.info.Types[call.Fun].IsType() {
			return e
		}

		e = call.Args[0]
	}
}

func (s *reachScan) isReach(n ast.Node) bool {
	switch x := n.(type) {
	case *ast.ReturnStmt:
		return slices.ContainsFunc(x.Results, s.isElem)
	case *ast.CallExpr:
		return s.passesOn(x)
	default:
		return s.isAssertion(n)
	}
}

func (s *reachScan) isAssertion(n ast.Node) bool {
	ta, ok := n.(*ast.TypeAssertExpr)

	return ok && s.isElem(ta.X)
}

// passesOn reports whether call hands an element, or a list as something else
// than a handler list, to a function of this module outside package server. A
// function that takes a handler list is checked where it is declared.
func (s *reachScan) passesOn(call *ast.CallExpr) bool {
	fn, pkg := s.callee(call.Fun)
	if pkg == serverPath || !strings.HasPrefix(pkg+"/", modulePath+"/") {
		return false
	}

	var sig *types.Signature
	if fn != nil {
		sig, _ = fn.Type().Underlying().(*types.Signature)
	}

	for i, arg := range call.Args {
		if s.isElem(arg) || s.isList(arg) && !s.isListType(paramType(sig, i)) {
			return true
		}
	}

	return false
}

// callee returns the function or function value fun names, as declared (not
// instantiated), and its import path. The function is nil when its package
// is outside server/.
func (s *reachScan) callee(fun ast.Expr) (fn types.Object, pkg string) {
	switch x := ast.Unparen(fun).(type) {
	case *ast.Ident:
		fn = s.info.Uses[x]
	case *ast.SelectorExpr:
		if id, ok := x.X.(*ast.Ident); ok {
			if p, isPkg := s.info.Uses[id].(*types.PkgName); isPkg {
				pkg = p.Imported().Path()
			}
		}

		fn = s.info.Uses[x.Sel]
	case *ast.IndexExpr:
		return s.callee(x.X)
	case *ast.IndexListExpr:
		return s.callee(x.X)
	}

	if fn != nil && fn.Pkg() != nil {
		pkg = fn.Pkg().Path()
	}

	return fn, pkg
}

// paramType returns the type of parameter i of sig, or nil. A list can reach
// a variadic parameter only as hs..., so the variadic slice is its type.
func paramType(sig *types.Signature, i int) types.Type {
	if sig == nil || sig.Params().Len() == 0 {
		return nil
	}

	return sig.Params().At(min(i, sig.Params().Len()-1)).Type()
}
