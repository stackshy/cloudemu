package archguard

import (
	"go/ast"
	"go/token"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// serverStateScope is every layer that must hold no durable state of its
// own: the Server layer (the cmd/cloudemu process, serverkit and admin
// included), the portable services, the features and the internal packages.
func serverStateScope() []string {
	return []string{"cmd/", "server/", "services/", "features/", "internal/"}
}

// serverStateClasses are the classes a server-state line may have. Each says why
// the state is allowed where it is; there is none for state that still has to
// move into its provider.
func serverStateClasses() []string {
	return []string{"process", "static", "building-block", "interceptor"}
}

// TestGuardServerState finds state outside the Provider layer, in
// serverStateScope. A holder is
// (1) a struct with a mutex, sync.Map, atomic, memstore.Store or channel
// field; (2) a struct a New* function returns, or one reachable from it
// through a field, whose methods (other than New*, Set*, With*, Register*)
// write its fields, promoted ones included, each reported under the struct
// that declares it; (3) a function literal that escapes (returned, stored,
// or passed to Handle*, HandlerFunc, Register*, Set* or Go) and writes a
// captured map, slice or counter; (4) a call in server/** to a features/**
// or internal/** constructor whose result is a holder. Lines are
// <pkg>.<Type>.<field>, <file>:<Func>:<var> or <file>:<Func>:<pkg>.<ctor>.
func TestGuardServerState(t *testing.T) {
	s := repo(t)
	pkgs := s.packages(t, prodFiles(s.files, serverStateScope(), testSupport()...))

	checkRatchetClasses(t, "server_state", serverStateSites(pkgs), serverStateClasses()...)
}

func TestServerStateFixtures(t *testing.T) {
	pkgFixtures(t, "serverstate", serverStateSites)
}

// serverStateSites returns the holder fields, escaping closures and
// construction sites of pkgs.
func serverStateSites(pkgs []*goPkg) []site {
	var out []site

	holders := map[string]map[string]bool{} // import path -> holder types
	for _, p := range pkgs {
		hs := stateHolders(p)
		holders[modulePath+"/"+p.dir] = map[string]bool{}

		for _, typ := range slices.Sorted(maps.Keys(hs)) {
			holders[modulePath+"/"+p.dir][typ] = true

			for _, f := range hs[typ] {
				out = append(out, site{key: p.dir + "." + typ + "." + f.name, pos: p.pos(f.node)})
			}
		}

		out = append(out, escapingClosures(p)...)
	}

	ctors := holderCtors(pkgs, holders)

	for _, p := range pkgs {
		if strings.HasPrefix(p.dir, "server/") {
			out = append(out, constructionSites(p, ctors)...)
		}
	}

	slices.SortFunc(out, func(a, b site) int { return strings.Compare(a.key+a.pos, b.key+b.pos) })

	return out
}

// stateHolders returns each holder struct of p with the fields that make it
// one: its concurrency fields and the fields its methods write.
func stateHolders(p *goPkg) map[string][]field {
	written := map[string]map[string]bool{}

	for recv, ms := range p.methods {
		for name, fn := range ms {
			if isCtorName(name) || fn.Body == nil {
				continue
			}

			for _, names := range writtenChains(fn) {
				typ, f := p.promotedField(recv, names)
				if written[typ] == nil {
					written[typ] = map[string]bool{}
				}

				written[typ][f] = true
			}
		}
	}

	built := ctorReachable(p)
	out := map[string][]field{}

	for name, ts := range p.types {
		st, ok := ts.Type.(*ast.StructType)
		if !ok {
			continue
		}

		var sync, wrote []field

		for _, f := range fields(st) {
			switch {
			case syncKind(p.file(name), f.typ) != "":
				sync = append(sync, f)
			case written[name][f.name]:
				wrote = append(wrote, f)
			}
		}

		if len(sync) > 0 || (built[name] && len(wrote) > 0) {
			out[name] = append(sync, wrote...)
		}
	}

	return out
}

// isCtorName reports whether a method only builds or configures its value.
func isCtorName(name string) bool {
	for _, p := range []string{"New", "Set", "With", "Register"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}

	return false
}

// writtenChains returns, for each write a method makes through its receiver,
// the selector names after the receiver: a.b.c[k] = v gives b, c.
func writtenChains(fn *ast.FuncDecl) [][]string {
	recv := recvName(fn)
	if recv == "" || recv == "_" {
		return nil
	}

	var out [][]string

	ast.Inspect(fn.Body, func(n ast.Node) bool {
		ws, _ := writes(n)
		for _, w := range ws {
			if base, names := selectorChain(w); base == recv && len(names) > 0 {
				out = append(out, names)
			}
		}

		return true
	})

	return out
}

// promotedField returns the struct and the field that the selector names
// after a value of struct typ reach. Go promotes the fields of an embedded
// struct, so with an embedded *set both a.x and a.set.x are the field x of
// set: state is reported where it is declared, and embedding cannot hide it.
// The embedded struct must be declared in the same package.
func (p *goPkg) promotedField(typ string, names []string) (string, string) {
	for i, name := range names {
		owner, f, ok := p.fieldOwner(typ, name)
		if !ok {
			return typ, name
		}

		inner := embeddedStruct(p, f)
		if inner == "" || i == len(names)-1 {
			return owner, name
		}

		typ = inner
	}

	return typ, ""
}

// fieldOwner returns the struct that declares the field name of typ: typ
// itself or, as in Go, the shallowest struct it embeds that has the field.
func (p *goPkg) fieldOwner(typ, name string) (string, field, bool) {
	seen := map[string]bool{}

	for level := []string{typ}; len(level) > 0; {
		var next []string

		for _, t := range level {
			if seen[t] {
				continue
			}

			seen[t] = true

			for _, f := range fields(p.structType(t)) {
				if f.name == name {
					return t, f, true
				}

				if inner := embeddedStruct(p, f); inner != "" {
					next = append(next, inner)
				}
			}
		}

		level = next
	}

	return "", field{}, false
}

// embeddedStruct returns the struct of p that f embeds, or "".
func embeddedStruct(p *goPkg, f field) string {
	if len(f.node.Names) > 0 {
		return ""
	}

	id, ok := genericBase(derefType(f.typ)).(*ast.Ident)
	if !ok || p.structType(id.Name) == nil {
		return ""
	}

	return id.Name
}

// ctorReachable returns the struct types an exported New* function returns,
// and the struct types reachable from them through fields.
func ctorReachable(p *goPkg) map[string]bool {
	out := map[string]bool{}

	var queue []string

	for name, fn := range p.funcs {
		if !strings.HasPrefix(name, "New") || fn.Type.Results == nil {
			continue
		}

		for _, r := range fn.Type.Results.List {
			if id, ok := derefType(r.Type).(*ast.Ident); ok && p.structType(id.Name) != nil && !out[id.Name] {
				out[id.Name] = true
				queue = append(queue, id.Name)
			}
		}
	}

	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]

		for _, f := range fields(p.structType(name)) {
			if id, ok := genericBase(derefType(f.typ)).(*ast.Ident); ok && p.structType(id.Name) != nil && !out[id.Name] {
				out[id.Name] = true
				queue = append(queue, id.Name)
			}
		}
	}

	return out
}

// escapingClosures returns every function literal that escapes its function
// and writes a map, slice or counter declared in that function.
func escapingClosures(p *goPkg) []site {
	var out []site

	for _, rel := range slices.Sorted(maps.Keys(p.files)) {
		for _, d := range p.files[rel].Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}

			for _, lit := range escapingLits(fn.Body) {
				for _, v := range capturedWrites(fn, lit) {
					out = append(out, site{key: declKey(rel, fn) + ":" + v.Name, pos: p.pos(v)})
				}
			}
		}
	}

	return out
}

// escapingLits returns the function literals of body that are returned,
// stored in a field, map or composite literal, or passed to a registering
// call.
func escapingLits(body *ast.BlockStmt) []*ast.FuncLit {
	var out []*ast.FuncLit

	add := func(e ast.Expr) {
		if lit, ok := e.(*ast.FuncLit); ok {
			out = append(out, lit)
		}
	}

	ast.Inspect(body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.ReturnStmt:
			for _, r := range n.Results {
				add(r)
			}
		case *ast.AssignStmt:
			for i, l := range n.Lhs {
				if _, isIdent := l.(*ast.Ident); !isIdent && i < len(n.Rhs) {
					add(n.Rhs[i])
				}
			}
		case *ast.KeyValueExpr:
			add(n.Value)
		case *ast.CallExpr:
			if registers(typeName(n.Fun)) {
				for _, a := range n.Args {
					add(a)
				}
			}
		}

		return true
	})

	return out
}

func registers(name string) bool {
	if name == "Go" || name == "HandlerFunc" {
		return true
	}

	for _, p := range []string{"Handle", "Register", "Set"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}

	return false
}

// capturedWrites returns the identifiers lit writes as a map or slice
// element, with delete, clear, append, ++, -- or op= that fn declares
// outside lit.
func capturedWrites(fn *ast.FuncDecl, lit *ast.FuncLit) []*ast.Ident {
	outer := map[string]bool{}

	declare := func(id *ast.Ident) {
		if id.Pos() < lit.Pos() || id.Pos() >= lit.End() {
			outer[id.Name] = true
		}
	}

	for _, list := range []*ast.FieldList{fn.Type.Params, fn.Type.Results} {
		if list != nil {
			for _, f := range list.List {
				for _, n := range f.Names {
					declare(n)
				}
			}
		}
	}

	ast.Inspect(fn.Body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			if n.Tok == token.DEFINE {
				for _, l := range n.Lhs {
					if id, ok := l.(*ast.Ident); ok {
						declare(id)
					}
				}
			}
		case *ast.ValueSpec:
			for _, id := range n.Names {
				declare(id)
			}
		}

		return true
	})

	var out []*ast.Ident

	seen := map[string]bool{}

	ast.Inspect(lit.Body, func(n ast.Node) bool {
		ws, plain := writes(n)
		for i, w := range ws {
			id, elem := counterOrElement(n, w, plain, i)
			if id != nil && outer[id.Name] && !seen[id.Name] && (elem || !plain) {
				seen[id.Name] = true
				out = append(out, id)
			}
		}

		return true
	})

	return out
}

// counterOrElement returns the local identifier a write changes when it is
// a map or slice element, delete/clear, ++/--, op= or x = append(x, ...).
func counterOrElement(n ast.Node, w ast.Expr, plain bool, i int) (*ast.Ident, bool) {
	switch x := w.(type) {
	case *ast.IndexExpr:
		id, ok := x.X.(*ast.Ident)

		return id, ok
	case *ast.Ident:
		if !plain {
			return x, true
		}

		as, ok := n.(*ast.AssignStmt)
		if !ok || i >= len(as.Rhs) {
			return nil, false
		}

		if call, ok := as.Rhs[i].(*ast.CallExpr); ok {
			if fn, ok := call.Fun.(*ast.Ident); ok && fn.Name == "append" {
				return x, true
			}
		}
	}

	return nil, false
}

// holderCtors maps "<import path>.<func>" to the holder type a constructor
// of a features/** or internal/** package returns.
func holderCtors(pkgs []*goPkg, holders map[string]map[string]bool) map[string]bool {
	out := map[string]bool{}

	for _, p := range pkgs {
		if !strings.HasPrefix(p.dir, "features/") && !strings.HasPrefix(p.dir, "internal/") {
			continue
		}

		ip := modulePath + "/" + p.dir

		for name, fn := range p.funcs {
			if !ast.IsExported(name) || fn.Type.Results == nil || len(fn.Type.Results.List) == 0 {
				continue
			}

			if id, ok := derefType(genericBase(derefType(fn.Type.Results.List[0].Type))).(*ast.Ident); ok && holders[ip][id.Name] {
				out[ip+"."+name] = true
			}
		}
	}

	return out
}

// constructionSites returns the calls in p to a constructor of ctors.
func constructionSites(p *goPkg, ctors map[string]bool) []site {
	var out []site

	for _, rel := range slices.Sorted(maps.Keys(p.files)) {
		f := p.files[rel]

		imports := map[string]string{}

		for _, imp := range f.Imports {
			if ip, err := strconv.Unquote(imp.Path.Value); err == nil {
				imports[importName(f, ip)] = ip
			}
		}

		for _, d := range f.Decls {
			ast.Inspect(d, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}

				sel, ok := genericBase(call.Fun).(*ast.SelectorExpr)
				if !ok {
					return true
				}

				if x, ok := sel.X.(*ast.Ident); ok && ctors[imports[x.Name]+"."+sel.Sel.Name] {
					out = append(out, site{key: declKey(rel, d) + ":" + x.Name + "." + sel.Sel.Name, pos: p.pos(call)})
				}

				return true
			})
		}
	}

	return out
}
