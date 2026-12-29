package archguard

import (
	"go/ast"
	"go/token"
	"maps"
	"slices"
	"strings"
	"testing"
)

// TestGuardPackageState finds process-wide state in package variables: a
// variable whose type is an atomic, sync.Map, sync.Mutex, sync.RWMutex,
// sync.Pool or a channel, and a variable written outside init, its
// declaration or a sync.Once function. A sync.Once, OnceFunc, OnceValue or
// OnceValues value is a site when its function calls crypto/rand, time.Now
// or idgen, directly or through the package's own functions: it then holds a
// value that differs per process and survives reset. Lines are
// path:name of the file that declares the variable.
func TestGuardPackageState(t *testing.T) {
	s := repo(t)
	pkgs := s.packages(t, prodFiles(s.files, []string{""}, append([]string{"contrib/", "examples/"}, testSupport()...)...))

	var sites []site
	for _, p := range pkgs {
		sites = append(sites, packageStateSites(p)...)
	}

	checkRatchetClasses(t, "package_state", sites, classAllow)
}

func TestPackageStateFixtures(t *testing.T) {
	pkgFixtures(t, "pkgstate", func(pkgs []*goPkg) []site {
		var out []site
		for _, p := range pkgs {
			out = append(out, packageStateSites(p)...)
		}

		return out
	})
}

// pkgVar is one package-level variable.
type pkgVar struct {
	file  string
	ident *ast.Ident
	typ   ast.Expr
	value ast.Expr
}

func packageStateSites(p *goPkg) []site {
	vars := packageVars(p)

	var out []site

	report := func(v pkgVar) {
		out = append(out, site{key: v.file + ":" + v.ident.Name, pos: p.pos(v.ident)})
	}

	written := writtenVars(p, vars)
	onceFns := onceFuncs(p, vars)

	for _, name := range slices.Sorted(maps.Keys(vars)) {
		v := vars[name]
		typ := v.typ

		if typ == nil {
			typ = valueType(v.value)
		}

		switch kind := syncKind(p.files[v.file], typ); {
		case kind == "atomic" || kind == "syncmap" || kind == "mutex" || kind == "rwmutex" || kind == "pool" || kind == "chan":
			report(v)
		case written[name]:
			report(v)
		case onceFns[name] != nil && callsVolatile(p, onceFns[name]):
			report(v)
		}
	}

	return out
}

// packageVars returns the package-level variables of p by name.
func packageVars(p *goPkg) map[string]pkgVar {
	out := map[string]pkgVar{}

	for rel, f := range p.files {
		for _, d := range f.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok || gd.Tok != token.VAR {
				continue
			}

			for _, spec := range gd.Specs {
				vs := spec.(*ast.ValueSpec) //nolint:forcetypeassert // a var declaration holds value specs

				for i, id := range vs.Names {
					if id.Name == "_" {
						continue
					}

					v := pkgVar{file: rel, ident: id, typ: vs.Type}
					if i < len(vs.Values) {
						v.value = vs.Values[i]
					}

					out[id.Name] = v
				}
			}
		}
	}

	return out
}

// writtenVars returns the package variables written, or passed by address
// to a sync/atomic function, outside init and outside a sync.Once function.
func writtenVars(p *goPkg, vars map[string]pkgVar) map[string]bool {
	out := map[string]bool{}

	for _, f := range p.files {
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil || (fn.Recv == nil && fn.Name.Name == "init") {
				continue
			}

			locals := localNames(fn)
			once := onceLits(fn.Body)

			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if lit, ok := n.(*ast.FuncLit); ok && once[lit] {
					return false
				}

				ws, _ := writes(n)
				targets := append(ws, atomicTargets(f, n)...)

				for _, w := range targets {
					if base, _ := selectorChain(w); base != "" && !locals[base] {
						if _, isVar := vars[base]; isVar {
							out[base] = true
						}
					}
				}

				return true
			})
		}
	}

	return out
}

// atomicTargets returns the operands of &x arguments to a sync/atomic call.
func atomicTargets(f *ast.File, n ast.Node) []ast.Expr {
	call, ok := n.(*ast.CallExpr)
	if !ok {
		return nil
	}

	if _, ok := isPkgSel(call.Fun, importName(f, "sync/atomic")); !ok {
		return nil
	}

	var out []ast.Expr

	for _, a := range call.Args {
		if u, ok := a.(*ast.UnaryExpr); ok && u.Op == token.AND {
			out = append(out, u.X)
		}
	}

	return out
}

// localNames returns the names a function declares: parameters, results,
// := and var.
func localNames(fn *ast.FuncDecl) map[string]bool {
	out := map[string]bool{}

	for _, list := range []*ast.FieldList{fn.Recv, fn.Type.Params, fn.Type.Results} {
		if list == nil {
			continue
		}

		for _, f := range list.List {
			for _, n := range f.Names {
				out[n.Name] = true
			}
		}
	}

	ast.Inspect(fn.Body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			if n.Tok == token.DEFINE {
				for _, l := range n.Lhs {
					if id, ok := l.(*ast.Ident); ok {
						out[id.Name] = true
					}
				}
			}
		case *ast.ValueSpec:
			for _, id := range n.Names {
				out[id.Name] = true
			}
		case *ast.FuncLit:
			for _, f := range n.Type.Params.List {
				for _, id := range f.Names {
					out[id.Name] = true
				}
			}
		case *ast.RangeStmt:
			for _, e := range []ast.Expr{n.Key, n.Value} {
				if id, ok := e.(*ast.Ident); ok && n.Tok == token.DEFINE {
					out[id.Name] = true
				}
			}
		}

		return true
	})

	return out
}

// onceLits returns the function literals passed to a .Do call (sync.Once).
func onceLits(body *ast.BlockStmt) map[*ast.FuncLit]bool {
	out := map[*ast.FuncLit]bool{}

	ast.Inspect(body, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok && typeName(call.Fun) == "Do" && len(call.Args) == 1 {
			if lit, ok := call.Args[0].(*ast.FuncLit); ok {
				out[lit] = true
			}
		}

		return true
	})

	return out
}

// onceFuncs maps each sync.Once-like variable to the function it runs: the
// argument of sync.OnceFunc, OnceValue or OnceValues in its declaration, or
// of a <var>.Do call anywhere in the package.
func onceFuncs(p *goPkg, vars map[string]pkgVar) map[string]ast.Node {
	out := map[string]ast.Node{}

	for name, v := range vars {
		call, ok := v.value.(*ast.CallExpr)
		if !ok || len(call.Args) != 1 {
			continue
		}

		if fn, ok := isPkgSel(genericBase(call.Fun), importName(p.files[v.file], "sync")); ok && strings.HasPrefix(fn, "Once") {
			out[name] = call.Args[0]
		}
	}

	for _, f := range p.files {
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) != 1 {
				return true
			}

			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Do" {
				return true
			}

			if base, names := selectorChain(sel.X); len(names) == 0 {
				if _, isVar := vars[base]; isVar {
					out[base] = call.Args[0]
				}
			}

			return true
		})
	}

	return out
}

// callsVolatile reports whether fn (a function literal or the name of a
// package function) calls crypto/rand, time.Now or idgen, directly or
// through calls to other functions of the package. A function only named,
// not called, and a nested function literal are not followed: they do not
// run when the value is built.
func callsVolatile(p *goPkg, fn ast.Node) bool {
	seen := map[ast.Node]bool{}

	var visit func(n ast.Node, f *ast.File) bool

	visit = func(n ast.Node, f *ast.File) bool {
		if n == nil || seen[n] {
			return false
		}

		seen[n] = true
		found := false

		ast.Inspect(n, func(m ast.Node) bool {
			if _, isLit := m.(*ast.FuncLit); isLit && m != n {
				return false
			}

			call, ok := m.(*ast.CallExpr)
			if found || !ok {
				return !found
			}

			switch callee := call.Fun.(type) {
			case *ast.SelectorExpr:
				found = volatileSel(f, callee)
			case *ast.Ident:
				if decl, ok := p.funcs[callee.Name]; ok {
					found = visit(decl, p.files[p.declFile[decl]])
				}
			}

			return !found
		})

		return found
	}

	if id, ok := fn.(*ast.Ident); ok {
		decl, isFunc := p.funcs[id.Name]
		if !isFunc {
			return false
		}

		return visit(decl, p.files[p.declFile[decl]])
	}

	for _, f := range p.files {
		if f.Pos() <= fn.Pos() && fn.End() <= f.End() {
			return visit(fn, f)
		}
	}

	return false
}

// volatileSel reports whether sel is crypto/rand.<x>, time.Now or
// idgen.<x> in file f.
func volatileSel(f *ast.File, sel *ast.SelectorExpr) bool {
	if _, ok := isPkgSel(sel, importName(f, "crypto/rand")); ok {
		return true
	}

	if name, ok := isPkgSel(sel, importName(f, "time")); ok && name == "Now" {
		return true
	}

	_, ok := isPkgSel(sel, importName(f, modulePath+"/internal/idgen"))

	return ok
}
