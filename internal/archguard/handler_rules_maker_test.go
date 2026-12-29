package archguard

import (
	"go/ast"
	"slices"
)

// makerKind says when a helper creates a rule error.
type makerKind int

const (
	notMaker    makerKind = iota
	makesAlways           // invalidArg(msg)
	makesIf               // requireField(name, value): refuses a wrong argument
)

// maker is a helper that creates a rule error for its callers. at is the
// refusal the callers hold instead of the helper.
type maker struct {
	kind makerKind
	at   ast.Node
}

// maker returns what the function call names makes.
func (fn *ruleFunc) maker(call *ast.CallExpr) maker {
	s, d := fn.callee(call)
	if d == nil {
		return maker{}
	}

	return s.makers[d]
}

// findMakers adds the functions and closures of the package that create a
// rule error for their callers and reports whether it found a new one.
func (s *ruleScan) findMakers() bool {
	found := false

	for _, fn := range s.fns {
		for _, c := range fn.closures {
			found = c.findMaker() || found
		}

		found = fn.findMaker() || found
	}

	return found
}

func (fn *ruleFunc) findMaker() bool {
	if fn.s.makers[fn.decl].kind != notMaker {
		return false
	}

	var m maker

	fn.sites(func(kind ruleKind, n ast.Node, stack []ast.Node) {
		if kind != ruleRefusal || m.kind != notMaker {
			return
		}

		if k := fn.makes(n, stack); k != notMaker {
			m = maker{kind: k, at: n}
		}
	})

	if m.kind != notMaker {
		fn.s.makers[fn.decl] = m
	}

	return m.kind != notMaker
}

// describesErrors reports whether d returns a wire.Table or a codec. Both say
// how errors are written and create none, so what d holds and a call of it are
// translation.
func describesErrors(d *ast.FuncDecl) bool {
	res := d.Type.Results
	if res == nil || res.NumFields() != 1 {
		return false
	}

	name := typeName(res.List[0].Type)

	return name == "Table" || name == "Codec"
}

// makes reports how the refusal n depends on the call of the function.
func (fn *ruleFunc) makes(n ast.Node, stack []ast.Node) makerKind {
	if call, ok := n.(*ast.CallExpr); ok && fn.maker(call).kind == makesIf {
		if fn.verdictOnly() && fn.onArguments(call.Args) {
			return makesIf
		}

		return notMaker
	}

	switch {
	case fn.always(n, stack):
		return makesAlways
	case fn.verdictOnly() && fn.onArguments(fn.conditions(n, stack)):
		return makesIf
	}

	return notMaker
}

// verdictOnly reports whether the function only checks: its one result is an
// error or a bool. A function that also returns a value decodes it, and one
// without a result is a route.
func (fn *ruleFunc) verdictOnly() bool {
	res := fn.decl.Type.Results
	if res == nil || res.NumFields() != 1 {
		return false
	}

	name := typeName(res.List[0].Type)

	return name == "bool" || name == "error" || errorType.MatchString(name)
}

// onArguments reports whether es read plain parameters of the function (a
// text, a number, a flag, a list of them), or locals computed from them, and
// nothing else but constants. A
// check of the fields of one request type is that request's own.
func (fn *ruleFunc) onArguments(es []ast.Expr) bool {
	found, other := false, false

	for _, e := range es {
		ast.Inspect(e, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.SelectorExpr:
				id, ok := n.X.(*ast.Ident)
				other = other || !ok || !fn.isImport(id.Name)

				return false
			case *ast.Ident:
				if b := fn.bound(n.Name, n.Pos()); b != nil {
					on := b.rhs != nil && fn.onArguments([]ast.Expr{b.rhs})
					found, other = found || on, other || !on

					break
				}

				switch typ := fn.params[n.Name]; {
				case typ == nil || n.Name == fn.writer || n.Name == fn.request:
				case plainType(typ):
					found = true
				default:
					other = true
				}
			}

			return true
		})
	}

	return found && !other
}

// plainType reports whether e is a built-in type, one of another package
// (time.Duration), or a pointer or list of one.
func plainType(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.Ident:
		return slices.Contains([]string{"string", "bool", "int", "int32", "int64", "uint32", "uint64", "float32", "float64", "any"}, x.Name)
	case *ast.SelectorExpr:
		return typeName(x.X) == "time"
	case *ast.StarExpr:
		return plainType(x.X)
	case *ast.ArrayType:
		return plainType(x.Elt)
	case *ast.Ellipsis:
		return plainType(x.Elt)
	}

	return false
}

// always reports whether every call of the function reaches n: no condition
// or loop around it and no return before it.
func (fn *ruleFunc) always(n ast.Node, stack []ast.Node) bool {
	for _, a := range stack {
		switch a.(type) {
		case *ast.IfStmt, *ast.CaseClause, *ast.ForStmt, *ast.RangeStmt, *ast.FuncLit:
			return false
		}
	}

	return !slices.ContainsFunc(fn.decl.Body.List, func(st ast.Stmt) bool { return st.End() < n.Pos() && returns(st) })
}

// eachMakerCall visits the helpers fn calls that always create an error, also
// where the call maps a driver error or answers an unknown route.
func (fn *ruleFunc) eachMakerCall(visit func(d *ast.FuncDecl)) {
	ast.Inspect(fn.decl.Body, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			if s, d := fn.callee(call); d != nil && s.makers[d].kind == makesAlways {
				visit(d)
			}
		}

		return true
	})
}

// heldByCallers returns the helper whose callers hold the refusal n: the
// function itself, or a closure around n.
func (fn *ruleFunc) heldByCallers(n ast.Node) *ast.FuncDecl {
	if fn.s.makers[fn.decl].at == n {
		return fn.decl
	}

	for _, c := range fn.closures {
		if fn.s.makers[c.decl].at == n {
			return c.decl
		}
	}

	return nil
}
