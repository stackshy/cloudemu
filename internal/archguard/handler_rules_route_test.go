package archguard

import (
	"go/ast"
	"go/token"
	"regexp"
	"slices"
	"strings"
)

// The names of a type that holds a parsed URL path, of a function that reads
// the route from a request, of a list of path segments, and of an answer that
// says no handler owns the request.
//
//nolint:gochecknoglobals // compiled patterns
var (
	routeType     = regexp.MustCompile(`(?i)(route|path|opargs)$`)
	routeReader   = regexp.MustCompile(`(?i)path|action|operation|method|verb|^(parse|match|split|decode)?route(of|from|for)?$`)
	pieceReader   = regexp.MustCompile(`^(is|has|trim|last|first|seg)([A-Z]|$)|(Of|Matches)$`)
	routeTable    = regexp.MustCompile(`(?i)(routes|handlers|paths)$`)
	handlerPicker = regexp.MustCompile(`(?i)pick|route|handler`)
	servingCall   = regexp.MustCompile(`(?i)^(serve|route|dispatch|handle|try)`)
	segmentList   = regexp.MustCompile(`(?i)^(parts|segs?|segments|rest|elems|sub)$`)
	segmentCount  = regexp.MustCompile(`(?i)^(count|len|depth)$`)
	splits        = regexp.MustCompile(`(?i)split|fields|segments|parts`)
	unservedName  = regexp.MustCompile(`(?i)not_?found|nosuch|unknown|unsupported|unrecogni|not_?implemented|not_?allowed`)
)

// answersNoRoute reports whether n answers a request that matched no route:
// its nearest condition is about the method, the URL path or the operation, n
// is in the default case of a switch that calls handlers, or n ends a
// function after its routes returned, passes on the URL path as what was not
// found, or says that the driver has no such operations.
func (fn *ruleFunc) answersNoRoute(n ast.Node, stack []ast.Node) bool {
	unserved := saysUnserved(n)
	if unserved && slices.ContainsFunc(created(n), fn.mentionsPath) {
		return true
	}

	g := nearest(n, stack)

	// if r.Method == "GET" { refuse }: the condition around it decides.
	for len(g.conds) == 1 && !g.orElse && fn.picksMethod(g.conds[0]) {
		if g = nearest(stack[g.at], stack[:g.at]); g.conds == nil && g.sw == nil {
			return false
		}
	}

	misses := func(e ast.Expr) bool { return !fn.misses(e, unserved) }

	switch {
	case g.sw != nil && g.conds == nil:
		if g.sw.Tag != nil {
			return fn.dispatches(g.sw) || fn.misses(g.sw.Tag, unserved)
		}

		return fn.dispatches(g.sw) || !slices.ContainsFunc(caseConds(g.sw), misses)
	case g.inner || (g.conds != nil && fn.searchedBefore(n, stack)):
		return false
	case g.sw != nil && g.sw.Tag != nil:
		return fn.misses(g.sw.Tag, unserved)
	case g.conds != nil:
		return !slices.ContainsFunc(g.conds, misses)
	}

	return fn.afterRoutes(n, unserved)
}

// misses reports whether cond holds for a request no handler serves: it asks
// for the route, for a group of operations the driver lacks, or whether a
// sub-route served the request. What a part of the path says counts only for
// an answer that says the route is unknown.
func (fn *ruleFunc) misses(cond ast.Expr, unserved bool) bool {
	if b, ok := cond.(*ast.BinaryExpr); ok && (b.Op == token.LOR || b.Op == token.LAND) {
		return fn.misses(b.X, unserved) && fn.misses(b.Y, unserved)
	}

	if u, ok := cond.(*ast.UnaryExpr); ok && u.Op == token.NOT && fn.serves(u.X) {
		return true
	}

	return fn.noDriver(cond) || (fn.routed(cond) && (unserved || fn.routeShape(cond)))
}

// afterRoutes reports whether n ends the function after its routes returned.
func (fn *ruleFunc) afterRoutes(n ast.Node, unserved bool) bool {
	var last ast.Stmt

	for _, st := range fn.decl.Body.List {
		if st.End() >= n.Pos() {
			break
		}

		if fn.dispatches(st) {
			return true
		}

		if returns(st) {
			last = st
		}
	}

	st, ok := last.(*ast.IfStmt)

	return ok && unserved && fn.picksMethod(st.Cond)
}

// picksMethod reports whether cond selects a method (r.Method == "GET"). A
// refusal under it is no answer to an unknown route, one after it is.
func (fn *ruleFunc) picksMethod(cond ast.Expr) bool {
	b, ok := cond.(*ast.BinaryExpr)

	return ok && b.Op == token.EQL && fn.isMethod(b.X) && typeName(b.X) != "Path"
}

// searchedBefore reports whether a statement before n in its block returns on
// something else than the route: n then says that a search found nothing.
func (fn *ruleFunc) searchedBefore(n ast.Node, stack []ast.Node) bool {
	st := statement(n, stack)

	for i := len(stack) - 1; i >= 0; i-- {
		var list []ast.Stmt

		switch a := stack[i].(type) {
		case *ast.BlockStmt:
			list = a.List
		case *ast.CaseClause:
			list = a.Body
		default:
			continue
		}

		return slices.ContainsFunc(list, func(s ast.Stmt) bool {
			if s == st || s.End() >= n.Pos() || !returns(s) {
				return false
			}

			switch s := s.(type) {
			case *ast.ForStmt, *ast.RangeStmt:
				return true
			case *ast.IfStmt:
				return !fn.routed(s.Cond) && !fn.dispatches(s)
			}

			return !fn.dispatches(s)
		})
	}

	return false
}

// noDriver reports whether cond holds when the driver lacks a group of
// operations: an unset field of the handler (h.iam == nil), or the result of
// a lookup without arguments (store, ok := h.snapshots()).
func (fn *ruleFunc) noDriver(cond ast.Expr) bool {
	lookup := func(e ast.Expr) bool {
		call, _, _ := fn.boundCall(e)
		if call == nil || len(call.Args) > 0 {
			return false
		}

		sel, ok := call.Fun.(*ast.SelectorExpr)

		return ok && fn.isReceiver(sel.X)
	}

	switch x := cond.(type) {
	case *ast.UnaryExpr:
		return x.Op == token.NOT && lookup(x.X)
	case *ast.BinaryExpr:
		if x.Op != token.EQL || typeName(x.Y) != "nil" {
			return false
		}

		sel, ok := x.X.(*ast.SelectorExpr)

		if !ok || !fn.isReceiver(sel.X) {
			return lookup(x.X)
		}

		_, isForeign := derefType(fn.typeOf(sel)).(*ast.SelectorExpr)

		return isForeign
	}

	return false
}

func (fn *ruleFunc) isReceiver(e ast.Expr) bool {
	name := recvName(fn.decl)

	return name != "" && typeName(e) == name
}

// saysUnserved reports whether the error n creates is a 404, or names an
// unknown or unsupported thing. It counts only next to a route condition.
func saysUnserved(n ast.Node) bool {
	found := false

	ast.Inspect(n, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.Ident:
			found = found || unservedName.MatchString(n.Name)
		case *ast.BasicLit:
			found = found || n.Value == "404" || (n.Kind == token.STRING && unservedName.MatchString(strings.ReplaceAll(n.Value, " ", "")))
		}

		return !found
	})

	return found
}

// routeShape reports whether cond asks only for the method or which parts the
// path has: a missing part, a number of segments, a path that did not parse.
// A check of what a part says (its length, its value) is a rule unless the
// answer is a 404.
func (fn *ruleFunc) routeShape(cond ast.Expr) bool {
	switch x := cond.(type) {
	case *ast.ParenExpr:
		return fn.routeShape(x.X)
	case *ast.UnaryExpr:
		return fn.routeShape(x.X)
	case *ast.Ident:
		return true // the ok of a parse
	case *ast.SelectorExpr:
		return fn.isMethod(x)
	case *ast.BinaryExpr:
		if x.Op == token.LAND || x.Op == token.LOR {
			return fn.routeShape(x.X) && fn.routeShape(x.Y)
		}

		if call, ok := x.X.(*ast.CallExpr); ok && typeName(call.Fun) == "len" && len(call.Args) == 1 {
			return fn.isSegments(call.Args[0])
		} else if ok && len(call.Args) == 0 && segmentCount.MatchString(typeName(call.Fun)) {
			return true
		}

		return isZero(x.Y) || fn.isMethod(x.X) || fn.isMethod(x.Y)
	}

	return false
}

// mentionsPath reports whether e holds r.URL.Path itself.
func (fn *ruleFunc) mentionsPath(e ast.Expr) bool {
	if b, ok := e.(*ast.BinaryExpr); ok {
		return fn.mentionsPath(b.X) || fn.mentionsPath(b.Y)
	}

	return fn.isMethod(e) && typeName(e) == "Path"
}

// isMethod reports whether e is r.Method or r.URL.Path, or a name for one.
func (fn *ruleFunc) isMethod(e ast.Expr) bool {
	if id, ok := e.(*ast.Ident); ok {
		b := fn.bound(id.Name, id.Pos())

		return b != nil && b.rhs != nil && b.n == 1 && !b.ranged && fn.isMethod(b.rhs)
	}

	base, names := selectorChain(e)

	return base != "" && base == fn.request && (slices.Equal(names, []string{"Method"}) || slices.Equal(names, []string{"URL", "Path"}))
}

// isSegments reports whether e is a list of path segments, not one segment.
func (fn *ruleFunc) isSegments(e ast.Expr) bool {
	if segmentList.MatchString(typeName(e)) {
		return true
	}

	if _, ok := fn.typeOf(e).(*ast.ArrayType); ok {
		return true
	}

	call, _, _ := fn.boundCall(e)

	return call != nil && splits.MatchString(typeName(call.Fun))
}

// routed reports whether e reads the route of the request and nothing else
// but constants.
func (fn *ruleFunc) routed(e ast.Expr) bool {
	route, only := fn.reads(e)

	return route && only
}

// reads reports whether e reads the route (the method, the URL path, the
// operation, or a value made from them) and whether it reads only that and
// constants.
func (fn *ruleFunc) reads(e ast.Expr) (route, only bool) {
	switch x := e.(type) {
	case *ast.BasicLit:
		return false, true
	case *ast.Ident:
		return fn.readsName(x)
	case *ast.ParenExpr:
		return fn.reads(x.X)
	case *ast.UnaryExpr:
		return fn.reads(x.X)
	case *ast.StarExpr:
		return fn.reads(x.X)
	case *ast.SliceExpr:
		return fn.reads(x.X)
	case *ast.BinaryExpr:
		return fn.readsAll(x.X, x.Y)
	case *ast.IndexExpr:
		if routeTable.MatchString(typeName(x.X)) {
			return fn.reads(x.Index)
		}

		return fn.readsAll(x.X, x.Index)
	case *ast.SelectorExpr:
		return fn.readsSelector(x)
	case *ast.CallExpr:
		return fn.readsCall(x)
	}

	return false, false
}

func (fn *ruleFunc) readsAll(es ...ast.Expr) (route, only bool) {
	only = true

	for _, e := range es {
		r, o := fn.reads(e)
		route, only = route || r, only && o
	}

	return route, only
}

func (fn *ruleFunc) readsName(id *ast.Ident) (route, only bool) {
	if b := fn.bound(id.Name, id.Pos()); b != nil {
		switch {
		case b.typ != nil:
			is := routeType.MatchString(typeName(b.typ))

			return is, is
		case b.rhs == nil:
			return false, false
		}

		return fn.reads(b.rhs)
	}

	if typ := fn.params[id.Name]; typ != nil {
		_, isList := typ.(*ast.ArrayType)
		is := fn.s.routed[fn.decl][id.Name] || routeType.MatchString(typeName(typ)) || (isList && segmentList.MatchString(id.Name))

		return is, is
	}

	_, isConst := fn.s.consts[id.Name]
	_, isVar := fn.s.vars[id.Name]

	return false, isConst || isVar || id.Name == "nil" || isBool(id)
}

func (fn *ruleFunc) readsSelector(x *ast.SelectorExpr) (route, only bool) {
	if id, ok := x.X.(*ast.Ident); ok && fn.isImport(id.Name) {
		return false, true
	}

	if base, names := selectorChain(x); base != "" && base == fn.request && len(names) > 0 {
		is := names[0] == "Method" || (len(names) > 1 && names[0] == "URL" && (names[1] == "Path" || names[1] == "RawPath"))

		return is, is
	}

	if slices.Contains([]string{"segs", "segments", "parts", "rest"}, x.Sel.Name) {
		return true, true
	}

	if v := fn.assigned(x, x.Pos()); v != nil {
		return fn.reads(v)
	}

	return fn.reads(x.X)
}

// computes reports whether call only computes a value from its arguments: a
// standard function on text, a conversion, a codec helper, or a function
// named for reading a path. A lookup in a catalog is a rule.
func (fn *ruleFunc) computes(call *ast.CallExpr) bool {
	name := typeName(call.Fun)

	switch x := call.Fun.(type) {
	case *ast.Ident:
		return slices.Contains([]string{"len", "string", "int"}, name) || routeReader.MatchString(name) || pieceReader.MatchString(name) ||
			decodeCallee.MatchString(name) || slices.ContainsFunc(call.Args, fn.isMethod)
	case *ast.SelectorExpr:
		id, ok := x.X.(*ast.Ident)
		if !ok || !fn.isImport(id.Name) {
			return true // a method: its receiver is read too
		}

		return slices.Contains([]string{"strings", "slices", "path", "url", "strconv"}, id.Name) ||
			(fn.f.server[id.Name] != nil && strings.HasPrefix(fn.f.server[id.Name].p.dir, "server/wire/"))
	}

	return false
}

// readsCall follows a call that computes a value from its arguments: a
// function, or a method of a route. A method of anything else reads state,
// but for the Get that reads the operation of an AWS request.
func (fn *ruleFunc) readsCall(call *ast.CallExpr) (route, only bool) {
	name := typeName(call.Fun)
	args := call.Args

	if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
		id, isIdent := sel.X.(*ast.Ident)

		switch {
		case name == "PathValue" || name == "EscapedPath":
			return true, true
		case name == "Get" && len(args) == 1 && slices.Contains([]string{"X-Amz-Target", "Action"}, fn.text(args[0])):
			return true, true
		case !isIdent || !fn.isImport(id.Name):
			args = append([]ast.Expr{sel.X}, args...)
		}
	}

	if handlerPicker.MatchString(name) && slices.ContainsFunc(args, fn.isMethod) {
		return true, true // it picks the handler
	}

	if !fn.computes(call) {
		return false, false
	}

	only = true

	for _, a := range args {
		if id, ok := a.(*ast.Ident); ok && id.Name == fn.request && routeReader.MatchString(name) {
			route = true

			continue
		}

		r, o := fn.reads(a)
		route, only = route || r, only && o
	}

	return route, only
}

// findRouted finds the parameters that get a part of the route at every call
// in the package, through helpers of helpers.
func (s *ruleScan) findRouted() {
	for again := true; again; {
		again = false
		routed, other := map[*ast.FuncDecl]map[string]bool{}, map[*ast.FuncDecl]map[string]bool{}

		for _, fn := range s.fns {
			fn.passes(routed, other)
		}

		for d, names := range routed {
			for name := range names {
				if other[d][name] || s.routed[d][name] {
					continue
				}

				mark(s.routed, d, name)

				again = true
			}
		}
	}
}

func mark(m map[*ast.FuncDecl]map[string]bool, d *ast.FuncDecl, name string) {
	if m[d] == nil {
		m[d] = map[string]bool{}
	}

	m[d][name] = true
}

// passes records which parameters of the package's functions get a part of
// the route, and which get something else, in the calls of fn.
func (fn *ruleFunc) passes(routed, other map[*ast.FuncDecl]map[string]bool) {
	ast.Inspect(fn.decl.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}

		s, d := fn.callee(call)
		if d == nil || s != fn.s {
			return true
		}

		for i, name := range paramNames(d) {
			if i >= len(call.Args) {
				break
			}

			switch route, only := fn.reads(call.Args[i]); {
			case !only:
				mark(other, d, name)
			case route:
				mark(routed, d, name)
			}
		}

		return true
	})
}

func paramNames(d *ast.FuncDecl) []string {
	var out []string

	for _, p := range d.Type.Params.List {
		for _, n := range p.Names {
			out = append(out, n.Name)
		}
	}

	return out
}

// dispatches reports whether n hands the response writer to a handler
// function and drops the result, as a route does, or returns when one of
// several handlers served the request (if h.serveTags(w, r, op) { return }).
// Writing a reply or an error is no route.
func (fn *ruleFunc) dispatches(n ast.Node) bool {
	found := false

	ast.Inspect(n, func(n ast.Node) bool {
		switch st := n.(type) {
		case *ast.ExprStmt:
			found = found || fn.handsOver(st.X)
		case *ast.IfStmt:
			found = found || (returns(st.Body) && fn.serves(st.Cond))
		}

		return !found
	})

	return found
}

// serves reports whether e asks handlers, one after the other, whether they
// served the request.
func (fn *ruleFunc) serves(e ast.Expr) bool {
	if b, ok := e.(*ast.BinaryExpr); ok && b.Op == token.LOR {
		return fn.serves(b.X) && fn.serves(b.Y)
	}

	call, ok := e.(*ast.CallExpr)

	return ok && servingCall.MatchString(typeName(call.Fun)) && fn.handsOver(e)
}

// handsOver reports whether e calls a function or method, not a codec's or an
// error writer, with the response writer.
func (fn *ruleFunc) handsOver(e ast.Expr) bool {
	call, ok := e.(*ast.CallExpr)
	if !ok || fn.writer == "" {
		return false
	}

	name := typeName(call.Fun)
	if errorCallee.MatchString(name) || strings.HasPrefix(strings.ToLower(name), "write") {
		return false
	}

	if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
		if id, ok := sel.X.(*ast.Ident); ok && fn.f.imports[id.Name] {
			return false
		}
	}

	return slices.ContainsFunc(call.Args, func(a ast.Expr) bool {
		id, ok := a.(*ast.Ident)

		return ok && id.Name == fn.writer
	})
}
