package archguard

import (
	"go/ast"
	"go/token"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// ruleCodes are the canonical codes (cerrors and grpc/codes share the names)
// that say a request breaks a rule of the service.
func ruleCodes() []string {
	return []string{"InvalidArgument", "NotFound", "AlreadyExists", "FailedPrecondition", "ResourceExhausted", "OutOfRange"}
}

// ruleStatuses are the HTTP statuses with those meanings, by number.
func ruleStatuses() map[string]string {
	return map[string]string{
		"400": "StatusBadRequest", "404": "StatusNotFound", "409": "StatusConflict", "412": "StatusPreconditionFailed",
		"413": "StatusRequestEntityTooLarge", "422": "StatusUnprocessableEntity",
	}
}

// The scanner knows an error by its name: the call that writes or builds it,
// its wire code and the name of the function that decodes.
//
//nolint:gochecknoglobals // compiled patterns
var (
	errorCallee = regexp.MustCompile(`(?i:err|exception|reject|invalid|badrequest|notfound|conflict|fail)|Fault`)
	errorType   = regexp.MustCompile(`(Error|Err|Exception)$`)
	wireCode    = regexp.MustCompile(`(?i)^[a-z][a-z0-9._]*$`)
	ruleWord    = regexp.MustCompile(`(?i)invalid|validation|not_?found|nosuch|exists|inuse|conflict|exceeded|badrequest|` +
		`precondition|duplicate|missing|mismatch|illegal|unsupported|outofrange`)
	decodeCallee    = regexp.MustCompile(`(?i)parse|decode|^(unmarshal|read|split|cut|scan|unquote|unescape|extract)`)
	decoderType     = regexp.MustCompile(`(?i)(parser|lexer|scanner|decoder|tokenizer|reader)$`)
	validatorName   = regexp.MustCompile(`^(?i:validate|check|verify|ensure|reject)([A-Z]|$)|(Problem|Violation)$`)
	forwardedParam  = regexp.MustCompile(`(?i)status|code`)
	errorPredicates = regexp.MustCompile(`^(Is|As|is)`)
)

// ruleScan finds the rules a package writes itself.
type ruleScan struct {
	p     *goPkg
	files map[string]*ruleFile
	fns   []*ruleFunc
	// makers are the functions whose callers hold the rule: they build or
	// write a rule error always (invalidArg, writeNotFound) or when an
	// argument is wrong (requireField, checkRange).
	makers map[*ast.FuncDecl]maker
	// routed holds the parameters that get a part of the URL path at every
	// call in the package.
	routed map[*ast.FuncDecl]map[string]bool
	// consts holds the package constants with their string value, "" for a
	// constant that is not a string literal.
	consts map[string]string
	// vars holds the names of the package variables, true for one that holds
	// a new error.
	vars map[string]bool
}

// ruleFile is a file with the names it uses for the packages the scanner
// knows, and the scans of the server packages it imports.
type ruleFile struct {
	file                       *ast.File
	cerrors, codes, http, fmts string
	server                     map[string]*ruleScan
	imports                    map[string]bool
}

// ruleScans indexes pkgs and finds the makers of each, across packages: a
// helper of a server/wire codec makes errors for its importers.
func ruleScans(pkgs []*goPkg) []*ruleScan {
	byPath := map[string]*ruleScan{}
	out := make([]*ruleScan, 0, len(pkgs))

	for _, p := range pkgs {
		s := &ruleScan{p: p, files: map[string]*ruleFile{}, makers: map[*ast.FuncDecl]maker{},
			routed: map[*ast.FuncDecl]map[string]bool{}, consts: map[string]string{}, vars: map[string]bool{}}
		s.indexValues()

		byPath[modulePath+"/"+p.dir] = s
		out = append(out, s)
	}

	for _, s := range out {
		for rel, f := range s.p.files {
			s.files[rel] = newRuleFile(f, byPath)
		}

		s.fns = s.funcs()
		s.findRouted()
	}

	for again := true; again; {
		again = false

		for _, s := range out {
			again = s.findMakers() || again
		}
	}

	return out
}

func newRuleFile(f *ast.File, byPath map[string]*ruleScan) *ruleFile {
	out := &ruleFile{file: f, cerrors: importName(f, cerrorsImport), codes: importName(f, "google.golang.org/grpc/codes"),
		http: importName(f, "net/http"), fmts: importName(f, "fmt"), server: map[string]*ruleScan{}, imports: map[string]bool{}}

	for _, imp := range f.Imports {
		ip, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}

		name := importName(f, ip)
		out.imports[name] = true

		if s := byPath[ip]; s != nil {
			out.server[name] = s
		}
	}

	return out
}

// indexValues records the constants and the error variables of the package.
func (s *ruleScan) indexValues() {
	for _, f := range s.p.files {
		for _, d := range f.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok || (gd.Tok != token.CONST && gd.Tok != token.VAR) {
				continue
			}

			for _, spec := range gd.Specs {
				if vs, ok := spec.(*ast.ValueSpec); ok {
					s.indexSpec(gd.Tok, vs)
				}
			}
		}
	}
}

func (s *ruleScan) indexSpec(tok token.Token, vs *ast.ValueSpec) {
	for i, name := range vs.Names {
		var v ast.Expr
		if i < len(vs.Values) {
			v = vs.Values[i]
		}

		if tok == token.CONST {
			s.consts[name.Name], _ = stringLit(v)

			continue
		}

		call, ok := v.(*ast.CallExpr)
		s.vars[name.Name] = ok && slices.Contains([]string{"New", "Newf", "Errorf"}, typeName(call.Fun)) &&
			strings.HasPrefix(strings.ToLower(name.Name), "err")
	}
}

// ruleFunc is one function body the scanner walks.
type ruleFunc struct {
	s    *ruleScan
	f    *ruleFile
	decl *ast.FuncDecl
	// params holds the type of each parameter, the receiver included.
	params map[string]ast.Expr
	// binds holds what each local name was given, in source order.
	binds map[string][]binding
	// called are the names of the called functions, locals included.
	called map[string]bool
	// closures are the function literals bound to a local name.
	closures        map[string]*ruleFunc
	writer, request string
}

// funcs returns the functions of the package in file order, with every
// function literal a package variable holds.
func (s *ruleScan) funcs() []*ruleFunc {
	var out []*ruleFunc

	for _, rel := range slices.Sorted(maps.Keys(s.files)) {
		f := s.files[rel]

		for _, d := range f.file.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok {
				if fn.Body != nil {
					out = append(out, newRuleFunc(s, f, fn, nil))
				}

				continue
			}

			ast.Inspect(d, func(n ast.Node) bool {
				lit, ok := n.(*ast.FuncLit)
				if ok {
					out = append(out, newRuleFunc(s, f, &ast.FuncDecl{Name: ast.NewIdent("_"), Type: lit.Type, Body: lit.Body}, nil))
				}

				return !ok
			})
		}
	}

	return out
}

// ruleKind is what a rule site does.
type ruleKind int

const (
	noRule      ruleKind = iota
	ruleRefusal          // builds or writes an error with a rule's meaning
	ruleMessage          // a validator returns the text of a refusal
	ruleDefault          // fills an unset value with a constant
)

// sites calls visit for every rule of the function that no exemption covers.
func (fn *ruleFunc) sites(visit func(kind ruleKind, n ast.Node, stack []ast.Node)) {
	if describesErrors(fn.decl) {
		return
	}

	var stack []ast.Node

	ast.Inspect(fn.decl.Body, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]

			return true
		}

		kind := fn.kind(n)
		if kind == ruleDefault || (kind != noRule && !fn.translates(n, stack)) {
			visit(kind, n, stack)
		}

		if kind == ruleRefusal || kind == ruleMessage {
			return false // an error wrapped in an error is one rule
		}

		stack = append(stack, n)

		return true
	})
}

func (fn *ruleFunc) kind(n ast.Node) ruleKind {
	switch n := n.(type) {
	case *ast.CallExpr:
		if fn.refusingCall(n) {
			return ruleRefusal
		}

		if fn.defaultingCall(n) {
			return ruleDefault
		}
	case *ast.CompositeLit:
		if fn.refusingValue(n) {
			return ruleRefusal
		}
	case *ast.IfStmt:
		if fn.fillsDefault(n) {
			return ruleDefault
		}
	case *ast.ReturnStmt:
		if fn.returnsSentinel(n) {
			return ruleRefusal
		}

		if fn.returnsMessage(n) {
			return ruleMessage
		}
	}

	return noRule
}

// refusingCall reports whether call creates a rule error: it passes a rule
// code or status, calls a maker, passes a wire code to an error function, or
// builds a plain error.
func (fn *ruleFunc) refusingCall(call *ast.CallExpr) bool {
	name := typeName(call.Fun)
	if errorPredicates.MatchString(name) || name == "append" || name == "panic" {
		return false
	}

	if _, d := fn.callee(call); d != nil && describesErrors(d) {
		return false
	}

	errish := errorCallee.MatchString(name)
	refuses, other := fn.meaning(call.Args, errish || strings.HasPrefix(strings.ToLower(name), "write"))

	switch {
	case refuses:
		return true
	case other || fn.forwards(call.Args):
		return false
	case fn.maker(call).kind != notMaker || fn.plainError(call):
		return true
	}

	return errish && slices.ContainsFunc(call.Args, func(a ast.Expr) bool {
		v := fn.text(a)
		id, isIdent := a.(*ast.Ident)

		return (wireCode.MatchString(v) && ruleWord.MatchString(v)) || (isIdent && fn.s.vars[id.Name])
	})
}

// refusingValue reports whether lit is an error value with a rule's meaning:
// a struct with a rule code or status, or of an error type.
func (fn *ruleFunc) refusingValue(lit *ast.CompositeLit) bool {
	switch lit.Type.(type) {
	case nil, *ast.MapType, *ast.ArrayType:
		return false // a table, or an element of one
	}

	vals := elements(lit)
	refuses, other := fn.meaning(vals, true)

	return refuses || (!other && len(vals) > 0 && errorType.MatchString(typeName(lit.Type)) && !fn.forwards(vals) && !fn.copies(lit))
}

// copies reports whether lit takes its code, or every value, from the fields
// of another value: itemError{Code: f.Code, ...} encodes a failure the driver
// returned.
func (fn *ruleFunc) copies(lit *ast.CompositeLit) bool {
	all := true

	for _, e := range lit.Elts {
		key, val := "", e
		if kv, ok := e.(*ast.KeyValueExpr); ok {
			key, val = typeName(kv.Key), kv.Value
		}

		base, names := selectorChain(val)
		copied := base != "" && len(names) > 0 && !fn.isImport(base)

		if copied && forwardedParam.MatchString(key) {
			return true
		}

		all = all && copied
	}

	return all
}

func elements(lit *ast.CompositeLit) []ast.Expr {
	out := make([]ast.Expr, 0, len(lit.Elts))

	for _, e := range lit.Elts {
		if kv, ok := e.(*ast.KeyValueExpr); ok {
			e = kv.Value
		}

		out = append(out, e)
	}

	return out
}

// meaning reports whether vals hold a rule code or status, or another HTTP
// status (405, 501, 416): an answer that is no rule. A bare number counts
// only where numbers are statuses.
func (fn *ruleFunc) meaning(vals []ast.Expr, numbers bool) (refuses, other bool) {
	for _, v := range vals {
		for _, pkg := range []string{fn.f.cerrors, fn.f.codes} {
			if name, ok := isPkgSel(v, pkg); ok && slices.Contains(ruleCodes(), name) {
				return true, false
			}
		}

		if name, ok := isPkgSel(v, fn.f.http); ok && strings.HasPrefix(name, "Status") {
			if slices.Contains(slices.Collect(maps.Values(ruleStatuses())), name) {
				return true, false
			}

			other = true
		}

		if lit, ok := v.(*ast.BasicLit); ok && numbers && ruleStatuses()[lit.Value] != "" {
			return true, false
		}
	}

	return false, other
}

// forwards reports whether vals pass on a status or code the function got as
// a parameter: writeError(w, status, code, msg) writes any error, and its
// callers name the meaning.
func (fn *ruleFunc) forwards(vals []ast.Expr) bool {
	return slices.ContainsFunc(vals, func(v ast.Expr) bool {
		id, ok := v.(*ast.Ident)

		return ok && fn.params[id.Name] != nil && forwardedParam.MatchString(id.Name)
	})
}

// plainError reports whether call is errors.New or fmt.Errorf.
func (fn *ruleFunc) plainError(call *ast.CallExpr) bool {
	if name, ok := isPkgSel(call.Fun, importName(fn.f.file, "errors")); ok {
		return name == "New"
	}

	name, ok := isPkgSel(call.Fun, fn.f.fmts)

	return ok && name == "Errorf"
}

// text returns the value of a string literal, constant or concatenation, or
// the name of another package's constant (driver.ExValidation).
func (fn *ruleFunc) text(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.BasicLit:
		v, _ := stringLit(x)

		return v
	case *ast.Ident:
		return fn.s.consts[x.Name]
	case *ast.BinaryExpr:
		return fn.text(x.X) + fn.text(x.Y)
	case *ast.SelectorExpr:
		if id, ok := x.X.(*ast.Ident); ok && fn.f.imports[id.Name] && id.Name != fn.f.http {
			return x.Sel.Name
		}
	}

	return ""
}

// returnsSentinel reports whether a return hands out a package error
// variable.
func (fn *ruleFunc) returnsSentinel(r *ast.ReturnStmt) bool {
	if len(r.Results) == 0 {
		return false
	}

	id, ok := r.Results[len(r.Results)-1].(*ast.Ident)

	return ok && fn.s.vars[id.Name]
}

// returnsMessage reports whether a validator that answers with a text
// ("" for a valid value) returns a refusal.
func (fn *ruleFunc) returnsMessage(r *ast.ReturnStmt) bool {
	res := fn.decl.Type.Results
	if !validatorName.MatchString(fn.decl.Name.Name) || res == nil || len(r.Results) == 0 ||
		typeName(res.List[len(res.List)-1].Type) != "string" {
		return false
	}

	switch x := r.Results[len(r.Results)-1].(type) {
	case *ast.BasicLit, *ast.Ident:
		return fn.text(x) != ""
	case *ast.BinaryExpr:
		return true
	case *ast.CallExpr:
		return !validatorName.MatchString(typeName(x.Fun))
	}

	return false
}
