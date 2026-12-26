package archguard

import (
	"go/ast"
	"go/token"
	"regexp"
	"slices"
)

// The names of a helper that fills in defaults and of one that returns a
// pointer to its argument.
//
//nolint:gochecknoglobals // compiled patterns
var (
	letterOrDigit  = regexp.MustCompile(`[A-Za-z0-9]`)
	defaultingCall = regexp.MustCompile(`(?i)default`)
	pointerTo      = regexp.MustCompile(`(?i)^(ptr|pointer|to|ref|string|bool|u?int(8|16|32|64)?|float(32|64)?)(ptr|to)?$`)
)

// fillsDefault reports whether st gives an unset value a constant:
//   - if x == "" { x = "STANDARD" }, a pointer to a constant included;
//   - if x == "" { return "STANDARD" };
//   - v := "STANDARD"; if x != "" { v = x }.
func (fn *ruleFunc) fillsDefault(st *ast.IfStmt) bool {
	cond, ok := st.Cond.(*ast.BinaryExpr)
	if !ok || !isZero(cond.Y) || fn.holdsError(cond.X) || fn.errResult(cond.X) {
		return false
	}

	base, names := selectorChain(cond.X)
	if base == "" {
		return false
	}

	same := func(e ast.Expr) bool {
		b, ns := selectorChain(unwrap(e))

		return b == base && slices.Equal(ns, names)
	}

	return slices.ContainsFunc(st.Body.List, func(s ast.Stmt) bool {
		switch s := s.(type) {
		case *ast.ReturnStmt:
			return cond.Op != token.NEQ && cond.Op != token.GTR && fn.returnsDefault(s)
		case *ast.AssignStmt:
			if len(s.Lhs) != 1 || len(s.Rhs) != 1 {
				return false
			}

			switch cond.Op {
			case token.EQL, token.LEQ:
				return same(s.Lhs[0]) && fn.fixed(s.Rhs[0])
			case token.NEQ, token.GTR:
				return same(s.Rhs[0]) && fn.preset(s.Lhs[0], st.Pos())
			}
		}

		return false
	})
}

// returnsDefault reports whether r returns a constant and no error. The text
// a validator returns is a refusal.
func (fn *ruleFunc) returnsDefault(r *ast.ReturnStmt) bool {
	return len(r.Results) > 0 && fn.fixed(r.Results[0]) && !fn.returnsMessage(r) &&
		!slices.ContainsFunc(r.Results[1:], func(e ast.Expr) bool {
			id, ok := e.(*ast.Ident)

			return !ok || (id.Name != "nil" && id.Name != "true")
		})
}

// preset reports whether the variable or field e was last given a constant
// before pos.
func (fn *ruleFunc) preset(e ast.Expr, pos token.Pos) bool {
	base, names := selectorChain(e)
	if len(names) == 0 {
		b := fn.bound(base, pos)

		return b != nil && b.rhs != nil && !b.ranged && fn.constant(unwrap(b.rhs))
	}

	v := fn.assigned(e, pos)

	return v != nil && fn.constant(unwrap(v))
}

// assigned returns what the field e was last given in the function before
// pos, or nil.
func (fn *ruleFunc) assigned(e ast.Expr, pos token.Pos) ast.Expr {
	var out ast.Expr

	base, names := selectorChain(e)

	ast.Inspect(fn.decl.Body, func(n ast.Node) bool {
		as, ok := n.(*ast.AssignStmt)
		if ok && as.End() < pos && len(as.Lhs) == 1 && len(as.Rhs) == 1 {
			if b, ns := selectorChain(as.Lhs[0]); b == base && slices.Equal(ns, names) {
				out = as.Rhs[0]
			}
		}

		return true
	})

	return out
}

// defaultingCall reports whether call is cmp.Or or a helper named for
// defaults with a constant last argument: orDefault(v.Type, "ipsec.1").
func (fn *ruleFunc) defaultingCall(call *ast.CallExpr) bool {
	name, isCmp := isPkgSel(call.Fun, importName(fn.f.file, "cmp"))

	return len(call.Args) > 1 && fn.constant(call.Args[len(call.Args)-1]) &&
		((isCmp && name == "Or") || defaultingCall.MatchString(typeName(call.Fun)))
}

// fixed reports whether e is a constant, or a pointer to one.
func (fn *ruleFunc) fixed(e ast.Expr) bool {
	if u, ok := e.(*ast.UnaryExpr); ok && u.Op == token.AND {
		id, ok := u.X.(*ast.Ident)
		if !ok {
			return false
		}

		b := fn.bound(id.Name, e.Pos())

		return b != nil && b.rhs != nil && !b.ranged && (fn.constant(unwrap(b.rhs)) || isBool(b.rhs))
	}

	if inner := unwrap(e); inner != e {
		return fn.constant(inner) || isBool(inner)
	}

	return fn.constant(e)
}

// unwrap returns the argument of a conversion or a pointer helper, and the
// value a pointer is read from.
func unwrap(e ast.Expr) ast.Expr {
	switch x := e.(type) {
	case *ast.CallExpr:
		if len(x.Args) == 1 && pointerTo.MatchString(typeName(x.Fun)) {
			return unwrap(x.Args[0])
		}
	case *ast.StarExpr:
		return x.X
	}

	return e
}

func isBool(e ast.Expr) bool {
	id, ok := e.(*ast.Ident)

	return ok && (id.Name == "true" || id.Name == "false")
}

func isZero(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.BasicLit:
		return x.Value == `""` || x.Value == "0"
	case *ast.Ident:
		return x.Name == "nil"
	}

	return false
}

// constant reports whether e is a non-zero literal or a named constant other
// than an HTTP status.
func (fn *ruleFunc) constant(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.BasicLit:
		return !isZero(x) && letterOrDigit.MatchString(x.Value)
	case *ast.Ident:
		_, ok := fn.s.consts[x.Name]

		return ok
	case *ast.SelectorExpr:
		id, ok := x.X.(*ast.Ident)

		return ok && fn.f.imports[id.Name] && id.Name != fn.f.http
	}

	return false
}
