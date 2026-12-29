package archguard

import (
	"go/ast"
	"go/token"
	"strings"
)

// binding is one thing a local name was given: result idx of rhs, an element
// of rhs when ranged, or a value of type typ.
type binding struct {
	from   token.Pos // where the name has the value
	rhs    ast.Expr
	idx, n int
	ranged bool
	typ    ast.Expr
}

// newRuleFunc indexes the names of a function. closures are the literals a
// closure sees around it, nil for a declared function.
func newRuleFunc(s *ruleScan, f *ruleFile, decl *ast.FuncDecl, closures map[string]*ruleFunc) *ruleFunc {
	if closures == nil {
		closures = map[string]*ruleFunc{}
	}

	fn := &ruleFunc{s: s, f: f, decl: decl, params: map[string]ast.Expr{}, binds: map[string][]binding{}, called: map[string]bool{},
		closures: closures}

	if name := recvName(decl); name != "" {
		fn.params[name] = decl.Recv.List[0].Type
	}

	for _, p := range decl.Type.Params.List {
		for _, n := range p.Names {
			fn.params[n.Name] = p.Type

			switch typeName(p.Type) {
			case "ResponseWriter":
				fn.writer = n.Name
			case "Request":
				fn.request = n.Name
			}
		}
	}

	fn.bind()

	return fn
}

// bind records the assignments, declarations, loops and literals' parameters
// of the function.
func (fn *ruleFunc) bind() {
	add := func(name ast.Expr, b binding) {
		if id, ok := name.(*ast.Ident); ok && id.Name != "_" {
			fn.binds[id.Name] = append(fn.binds[id.Name], b)
		}
	}

	values := func(names, vals []ast.Expr, typ ast.Expr, end token.Pos) {
		for i, name := range names {
			b := binding{from: end, typ: typ, n: 1}

			switch {
			case len(vals) == len(names):
				b.rhs = vals[i]
				fn.closure(name, vals[i])
			case len(vals) == 1:
				b.rhs, b.idx, b.n = vals[0], i, len(names)
			}

			add(name, b)
		}
	}

	ast.Inspect(fn.decl.Body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			values(n.Lhs, n.Rhs, nil, n.End())
		case *ast.ValueSpec:
			names := make([]ast.Expr, 0, len(n.Names))
			for _, id := range n.Names {
				names = append(names, id)
			}

			values(names, n.Values, n.Type, n.End())
		case *ast.RangeStmt:
			for _, name := range []ast.Expr{n.Key, n.Value} {
				add(name, binding{from: n.Body.Pos(), rhs: n.X, ranged: true})
			}
		case *ast.FuncLit:
			for _, p := range n.Type.Params.List {
				for _, name := range p.Names {
					add(name, binding{from: n.Body.Pos(), typ: p.Type})
				}
			}
		case *ast.CallExpr:
			fn.called[typeName(n.Fun)] = true
		}

		return true
	})
}

// closure records a function literal bound to name.
func (fn *ruleFunc) closure(name, val ast.Expr) {
	id, isIdent := name.(*ast.Ident)
	lit, isLit := val.(*ast.FuncLit)

	if isIdent && isLit {
		fn.closures[id.Name] = newRuleFunc(fn.s, fn.f, &ast.FuncDecl{Name: id, Type: lit.Type, Body: lit.Body}, fn.closures)
	}
}

// bound returns what name was last given before pos, or nil.
func (fn *ruleFunc) bound(name string, pos token.Pos) *binding {
	var out *binding

	for i, b := range fn.binds[name] {
		if b.from <= pos && (out == nil || b.from >= out.from) {
			out = &fn.binds[name][i]
		}
	}

	return out
}

// boundCall returns the call whose result e is, with the result's index and
// the number of results.
func (fn *ruleFunc) boundCall(e ast.Expr) (call *ast.CallExpr, idx, n int) {
	id, ok := e.(*ast.Ident)
	if !ok {
		return nil, 0, 0
	}

	b := fn.bound(id.Name, e.Pos())
	if b == nil || b.ranged {
		return nil, 0, 0
	}

	call, _ = b.rhs.(*ast.CallExpr)

	return call, b.idx, b.n
}

// callee returns the function, closure or method of a server package that
// call names, or nil. A method is found by the type of its receiver, or by
// name when the type is unknown and one type has the method.
func (fn *ruleFunc) callee(call *ast.CallExpr) (*ruleScan, *ast.FuncDecl) {
	switch x := call.Fun.(type) {
	case *ast.Ident:
		if c := fn.closures[x.Name]; c != nil {
			return fn.s, c.decl
		}

		if fn.params[x.Name] != nil || fn.binds[x.Name] != nil {
			return nil, nil
		}

		return fn.s, fn.s.p.funcs[x.Name]
	case *ast.SelectorExpr:
		if id, ok := x.X.(*ast.Ident); ok && fn.isImport(id.Name) {
			if s := fn.f.server[id.Name]; s != nil {
				return s, s.p.funcs[x.Sel.Name]
			}

			return nil, nil
		}

		if typ := fn.typeOf(x.X); typ != nil {
			return fn.s, fn.s.p.methods[typeName(localType(typ))][x.Sel.Name]
		}

		var found *ast.FuncDecl

		for _, ms := range fn.s.p.methods {
			if m := ms[x.Sel.Name]; m != nil {
				if found != nil {
					return nil, nil
				}

				found = m
			}
		}

		return fn.s, found
	}

	return nil, nil
}

// isImport reports whether name is an imported package here, not a parameter
// or a local of the same name.
func (fn *ruleFunc) isImport(name string) bool {
	return fn.f.imports[name] && fn.params[name] == nil && fn.binds[name] == nil
}

// localType returns the type a value of type e has in its own package: a
// type of another package is none of this one's.
func localType(e ast.Expr) ast.Expr {
	switch x := derefType(e).(type) {
	case *ast.Ident, *ast.IndexExpr, *ast.IndexListExpr:
		return genericBase(x)
	}

	return nil
}

// typeOf returns the declared type of e, or nil when the syntax does not say.
func (fn *ruleFunc) typeOf(e ast.Expr) ast.Expr {
	switch x := e.(type) {
	case *ast.ParenExpr:
		return fn.typeOf(x.X)
	case *ast.UnaryExpr:
		return fn.typeOf(x.X)
	case *ast.CompositeLit:
		return x.Type
	case *ast.CallExpr:
		return fn.returned(x, 0)
	case *ast.SelectorExpr:
		typ := localType(fn.typeOf(x.X))
		if typ == nil {
			return nil
		}

		for _, f := range fields(fn.s.p.structType(typeName(typ))) {
			if f.name == x.Sel.Name {
				return f.typ
			}
		}
	case *ast.Ident:
		b := fn.bound(x.Name, x.Pos())

		switch {
		case b == nil:
			return fn.params[x.Name]
		case b.typ != nil || b.ranged || b.rhs == nil:
			return b.typ
		case b.n == 1:
			return fn.typeOf(b.rhs)
		}

		if call, ok := b.rhs.(*ast.CallExpr); ok {
			return fn.returned(call, b.idx)
		}
	}

	return nil
}

// returned returns the type of result i of call. A type of another package
// becomes "?", which has no methods here.
func (fn *ruleFunc) returned(call *ast.CallExpr, i int) ast.Expr {
	s, d := fn.callee(call)

	typ := resultAt(d, i)
	if typ != nil && s != fn.s {
		return ast.NewIdent("?")
	}

	return typ
}

// resultAt returns the type of result i of a function, or nil.
func resultAt(d *ast.FuncDecl, i int) ast.Expr {
	if d == nil || d.Type.Results == nil {
		return nil
	}

	for _, r := range d.Type.Results.List {
		if i -= max(1, len(r.Names)); i < 0 {
			return r.Type
		}
	}

	return nil
}

// errResult reports whether e is the error a call returned, whatever its
// name: the last of several results, or the only one of a function that
// returns an error or decodes.
func (fn *ruleFunc) errResult(e ast.Expr) bool {
	call, idx, n := fn.boundCall(e)
	if call == nil || idx != n-1 {
		return false
	}

	_, d := fn.callee(call)
	if d != nil {
		name := typeName(resultAt(d, idx))

		return name == "error" || errorType.MatchString(name)
	}

	return n > 1 || decodeCallee.MatchString(strings.TrimPrefix(typeName(call.Fun), "New"))
}
