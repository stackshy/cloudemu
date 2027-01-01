package archguard

import (
	"go/ast"
	"go/token"
	"slices"
	"strings"
)

// translates reports whether the error n creates is the handler's own work:
// it carries an error value along, answers a failed decode or an error the
// driver returned, belongs to a parser, or says that no handler owns the
// request. The wording of a message never decides.
func (fn *ruleFunc) translates(n ast.Node, stack []ast.Node) bool {
	return slices.ContainsFunc(created(n), fn.holdsError) || fn.inDecoder(n, stack) || fn.mapsError(n, stack) ||
		fn.answersNoRoute(n, stack)
}

// created returns the values of the error n creates.
func created(n ast.Node) []ast.Expr {
	switch n := n.(type) {
	case *ast.CallExpr:
		return n.Args
	case *ast.CompositeLit:
		return elements(n)
	}

	return nil
}

// guard is the nearest condition around a node: an if, a case of a switch,
// or none. The node runs when conds hold (one of them for a case), or, in a
// default case, when no case matches.
type guard struct {
	conds  []ast.Expr
	sw     *ast.SwitchStmt
	orElse bool // the node is in the else branch
	at     int  // the index of the if or the case on the stack
	inner  bool // the node is in a loop, a literal or a type switch, with no condition nearer
}

// nearest returns the guard of n.
func nearest(n ast.Node, stack []ast.Node) guard {
	child := n

	for i := len(stack) - 1; i >= 0; i-- {
		switch a := stack[i].(type) {
		case *ast.IfStmt:
			if child == a.Body || child == a.Else {
				return guard{conds: []ast.Expr{a.Cond}, orElse: child == a.Else, at: i}
			}
		case *ast.CaseClause:
			sw, ok := stack[i-2].(*ast.SwitchStmt)
			if !ok {
				return guard{inner: true}
			}

			if _, isStmt := child.(ast.Stmt); isStmt {
				return guard{conds: a.List, sw: sw, at: i}
			}
		case *ast.ForStmt, *ast.RangeStmt, *ast.FuncLit:
			return guard{inner: true}
		}

		child = stack[i]
	}

	return guard{}
}

// conditions returns the expressions that decide whether n runs: its nearest
// condition, or for a node with none the conditions the function returned on
// before it.
func (fn *ruleFunc) conditions(n ast.Node, stack []ast.Node) []ast.Expr {
	g := nearest(n, stack)

	switch {
	case g.sw != nil && g.sw.Tag != nil:
		return append([]ast.Expr{g.sw.Tag}, g.conds...)
	case g.sw != nil && g.conds == nil:
		return caseConds(g.sw)
	case g.conds != nil || g.inner:
		return g.conds
	}

	var out []ast.Expr

	for _, st := range fn.decl.Body.List {
		if st.End() >= n.Pos() || !returns(st) {
			continue
		}

		switch st := st.(type) {
		case *ast.IfStmt:
			out = append(out, st.Cond)
		case *ast.SwitchStmt:
			if st.Tag != nil {
				out = append(out, st.Tag)
			}

			out = append(out, caseConds(st)...)
		}
	}

	return out
}

func caseConds(sw *ast.SwitchStmt) []ast.Expr {
	var out []ast.Expr

	for _, st := range sw.Body.List {
		if c, ok := st.(*ast.CaseClause); ok {
			out = append(out, c.List...)
		}
	}

	return out
}

// inDecoder reports whether the function is a parser's method, or a decoding
// function that returns a plain error about the raw text. A cerrors code in a
// parse function is a rule of the service, and so is an error about a value
// that is already decoded.
func (fn *ruleFunc) inDecoder(n ast.Node, stack []ast.Node) bool {
	if r := fn.decl.Recv; r != nil && len(r.List) > 0 && decoderType.MatchString(recvType(r.List[0].Type)) {
		return true
	}

	if !decodeCallee.MatchString(fn.decl.Name.Name) {
		return false
	}

	call, isCall := n.(*ast.CallExpr)
	if _, isReturn := n.(*ast.ReturnStmt); !isReturn && (!isCall || !fn.plainError(call)) {
		return false
	}

	return !slices.ContainsFunc(fn.conditions(n, stack), func(c ast.Expr) bool { return !fn.failed(c) && fn.readsValue(c) })
}

// readsValue reports whether e reads something decoded: a field of a decoded
// value, a number, a query or form value, or the length limit of a text. The
// raw text and its pieces are the parser's.
func (fn *ruleFunc) readsValue(e ast.Expr) bool {
	found := false

	ast.Inspect(e, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.CallExpr:
			if fn.failed(n) || fn.decodedOK(n) {
				return false
			}

			found = found || fn.readsParameter(n)

			if sel, ok := n.Fun.(*ast.SelectorExpr); ok {
				found = found || fn.readsValue(sel.X)
			}

			found = found || slices.ContainsFunc(n.Args, fn.readsValue)

			return false
		case *ast.SelectorExpr:
			base, _ := selectorChain(n)
			found = found || (base != "" && !fn.isImport(base) && !fn.routed(n) && !fn.parsedText(base, n.Pos()))

			return false
		case *ast.BinaryExpr:
			found = found || fn.limitsText(n)
		case *ast.Ident:
			found = found || fn.decodedValue(n)
		}

		return !found
	})

	return found
}

// readsParameter reports whether call reads one query, form or header value.
func (fn *ruleFunc) readsParameter(call *ast.CallExpr) bool {
	return slices.Contains([]string{"Get", "FormValue", "PostFormValue"}, typeName(call.Fun)) && len(call.Args) == 1 && !fn.routed(call)
}

// parsedText reports whether name holds what a parser of another module
// returned (url.Parse, arn.Parse): its fields are pieces of the text.
func (fn *ruleFunc) parsedText(name string, pos token.Pos) bool {
	call, _, _ := fn.boundCall(&ast.Ident{Name: name, NamePos: pos})
	if call == nil || !decodeCallee.MatchString(typeName(call.Fun)) {
		return false
	}

	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}

	pkg, ok := sel.X.(*ast.Ident)

	return ok && fn.isImport(pkg.Name) && fn.f.server[pkg.Name] == nil
}

// limitsText reports whether e is len(s) > max for a text s.
func (fn *ruleFunc) limitsText(e *ast.BinaryExpr) bool {
	call, ok := e.X.(*ast.CallExpr)

	return ok && typeName(call.Fun) == "len" && len(call.Args) == 1 && (e.Op == token.GTR || e.Op == token.GEQ) &&
		typeName(fn.typeOf(call.Args[0])) == "string"
}

// decodedValue reports whether id is a number, a query or form value, the
// target of a JSON or XML decode, or an element of a decoded list.
func (fn *ruleFunc) decodedValue(id *ast.Ident) bool {
	b := fn.bound(id.Name, id.Pos())
	if b == nil || b.rhs == nil {
		return b != nil && fn.decodeTarget(id)
	}

	if b.ranged {
		return fn.readsValue(b.rhs)
	}

	call, ok := b.rhs.(*ast.CallExpr)
	if !ok {
		_, isField := b.rhs.(*ast.SelectorExpr)

		return isField && fn.readsValue(b.rhs)
	}

	if _, isNumber := isPkgSel(call.Fun, importName(fn.f.file, "strconv")); isNumber {
		return b.idx == 0 && b.n > 1
	}

	return b.n == 1 && fn.readsParameter(call)
}

// decodeTarget reports whether a decoding call got &id before.
func (fn *ruleFunc) decodeTarget(id *ast.Ident) bool {
	found := false

	ast.Inspect(fn.decl.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if ok && call.End() < id.Pos() && decodeCallee.MatchString(typeName(call.Fun)) {
			found = found || slices.ContainsFunc(call.Args, func(a ast.Expr) bool {
				u, ok := a.(*ast.UnaryExpr)

				return ok && u.Op == token.AND && typeName(u.X) == id.Name
			})
		}

		return !found
	})

	return found
}

// holdsError reports whether e mentions an error value: a variable named err
// or ...Err, or an Error() call. The package's own error variables are new
// errors.
func (fn *ruleFunc) holdsError(e ast.Expr) bool {
	found := false

	ast.Inspect(e, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.Ident:
			found = found || (strings.HasSuffix(strings.ToLower(n.Name), "err") && !fn.s.vars[n.Name])
		case *ast.CallExpr:
			if sel, ok := n.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Error" && len(n.Args) == 0 {
				id, isIdent := sel.X.(*ast.Ident)
				found = found || !isIdent || !fn.s.vars[id.Name]
			}

			// The name of a called function is not a value.
			for _, a := range n.Args {
				found = found || fn.holdsError(a)
			}

			return false
		}

		return true
	})

	return found
}

// mapsError reports whether n runs only when an error is set: inside
// "if err != nil", a cerrors.Is or errors.As check, a failed decode, a case of
// a switch over the error or its code, or after "if err == nil { return }" with
// no condition of its own.
func (fn *ruleFunc) mapsError(n ast.Node, stack []ast.Node) bool {
	last := statement(n, stack)

	for i := range stack {
		child := n
		if i+1 < len(stack) {
			child = stack[i+1]
		}

		switch a := stack[i].(type) {
		case *ast.IfStmt:
			if (child == a.Body && fn.failed(a.Cond)) || (child == a.Else && fn.succeeded(a.Cond)) {
				return true
			}
		case *ast.CaseClause:
			if slices.ContainsFunc(a.List, fn.errorCase) || (child == last && fn.afterSuccess(a.Body, child)) {
				return true
			}
		case *ast.BlockStmt:
			if child == last && fn.afterSuccess(a.List, child) {
				return true
			}
		case *ast.SwitchStmt:
			if a.Tag != nil && fn.holdsError(a.Tag) {
				return true
			}
		}
	}

	return false
}

// statement returns the innermost statement of a block or case that holds n.
func statement(n ast.Node, stack []ast.Node) ast.Node {
	child := n

	for i := len(stack) - 1; i >= 0; i-- {
		switch stack[i].(type) {
		case *ast.BlockStmt, *ast.CaseClause:
			return child
		}

		child = stack[i]
	}

	return child
}

// afterSuccess reports whether a statement before child in list returns when
// no error is set.
func (fn *ruleFunc) afterSuccess(list []ast.Stmt, child ast.Node) bool {
	return slices.ContainsFunc(list, func(s ast.Stmt) bool {
		st, ok := s.(*ast.IfStmt)
		if !ok || st.End() >= child.Pos() || len(st.Body.List) == 0 || !fn.succeeded(st.Cond) {
			return false
		}

		_, ok = st.Body.List[len(st.Body.List)-1].(*ast.ReturnStmt)

		return ok
	})
}

// errorCase reports whether a case matches an error check or a cerrors code.
func (fn *ruleFunc) errorCase(e ast.Expr) bool {
	_, isCode := isPkgSel(e, fn.f.cerrors)

	return isCode || fn.failed(e)
}

// failed reports whether cond holds only when an error is set or a decode
// failed. "err != nil || n < 1" also checks a range, so it does not. A number
// below zero in a decoding function is a bad token or an unsigned field.
func (fn *ruleFunc) failed(cond ast.Expr) bool {
	switch x := cond.(type) {
	case *ast.ParenExpr:
		return fn.failed(x.X)
	case *ast.BinaryExpr:
		switch x.Op {
		case token.LOR:
			return fn.failed(x.X) && fn.failed(x.Y)
		case token.LAND:
			return fn.failed(x.X) || fn.failed(x.Y)
		case token.EQL:
			_, isCode := isPkgSel(x.Y, fn.f.cerrors)

			return isCode || (!isZero(x.Y) && fn.holdsError(x.X))
		case token.NEQ:
			return fn.holdsError(x.X) || fn.readFromError(x.X) || (typeName(x.Y) == "nil" && fn.errResult(x.X))
		case token.LSS:
			_, isVar := x.X.(*ast.Ident)

			return isVar && isZero(x.Y) && decodeCallee.MatchString(fn.decl.Name.Name)
		}
	case *ast.UnaryExpr:
		return x.Op == token.NOT && fn.decodedOK(x.X)
	case *ast.CallExpr:
		return fn.holdsError(x)
	case *ast.Ident:
		return fn.detailOK(x)
	}

	return false
}

// detailOK reports whether id is the ok result of cerrors.DetailOf[T](err): the
// driver's error carries that detail.
func (fn *ruleFunc) detailOK(id *ast.Ident) bool {
	call, idx, n := fn.boundCall(id)
	if call == nil || idx != 1 || n != 2 {
		return false
	}

	ix, ok := call.Fun.(*ast.IndexExpr)
	if !ok {
		return false
	}

	name, ok := isPkgSel(ix.X, fn.f.cerrors)

	return ok && name == "DetailOf" && slices.ContainsFunc(call.Args, fn.holdsError)
}

// readFromError reports whether e names what a function read from an error:
// exc := exceptionOf(err).
func (fn *ruleFunc) readFromError(e ast.Expr) bool {
	call, _, n := fn.boundCall(e)

	return call != nil && n == 1 && slices.ContainsFunc(call.Args, fn.holdsError)
}

// decodedOK reports whether e is the ok result of a decode, a decoding call
// itself (if !decodeJSON(w, r, &in)) or json.Valid.
func (fn *ruleFunc) decodedOK(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.Ident:
		b := fn.bound(x.Name, x.Pos())

		return b != nil && b.n > 1 && b.idx == b.n-1 && fn.decodes(x.Name, b)
	case *ast.CallExpr:
		_, isJSON := isPkgSel(x.Fun, importName(fn.f.file, "encoding/json"))

		return isJSON || decodeCallee.MatchString(typeName(x.Fun)) || fn.holdsError(x)
	}

	return false
}

// decodes reports whether the ok result b comes from a decoding call (v, ok
// := parseX(s)), a type assertion (v, ok := x.(string)) or a lookup whose
// value is then called (h, ok := routes[op]).
func (fn *ruleFunc) decodes(ok string, b *binding) bool {
	switch x := b.rhs.(type) {
	case *ast.CallExpr:
		return decodeCallee.MatchString(typeName(x.Fun))
	case *ast.TypeAssertExpr:
		return true
	case *ast.IndexExpr:
		if routeTable.MatchString(typeName(x.X)) {
			return true
		}

		for name := range fn.called {
			first := fn.bound(name, b.from)
			if name != ok && first != nil && first.from == b.from && first.rhs == b.rhs {
				return true
			}
		}
	}

	return false
}

// succeeded reports whether cond is "err == nil" or an ok of a decode.
func (fn *ruleFunc) succeeded(cond ast.Expr) bool {
	if b, ok := cond.(*ast.BinaryExpr); ok {
		return b.Op == token.EQL && isZero(b.Y) && (fn.holdsError(b.X) || (typeName(b.Y) == "nil" && fn.errResult(b.X)))
	}

	return fn.decodedOK(cond)
}

func returns(st ast.Stmt) bool {
	found := false

	ast.Inspect(st, func(n ast.Node) bool {
		if _, ok := n.(*ast.FuncLit); ok {
			return false
		}

		_, ok := n.(*ast.ReturnStmt)
		found = found || ok

		return !found
	})

	return found
}
