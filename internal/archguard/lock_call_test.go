package archguard

import (
	"go/ast"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// TestGuardNoServiceCallUnderLock keeps calls into other services outside a
// provider's lock: after a top-level Lock or RLock (on the receiver's mutex
// or on the mutex of a value the method holds) and before its Unlock (or to the end of the method after a deferred Unlock),
// no call on a receiver field typed as a services/*/driver interface, as an
// interface of the provider package itself or as
// outbound.Client, no call
// of a real engine (engineCall), no snapshot.Park or EnterContext of the
// writer Gate, no HoldKeys or ShareKey of an idempotency.Keys, and no call of
// a method of the same receiver that makes one. A
// service called under a lock can call back and deadlock, and its latency
// holds every other caller; a scope that parks or enters under a lock lets a
// snapshot see half-done state. An engine call does both: it can take
// seconds, and the view serve gives a provider parks the scope for it.
// The function given to Update, UpdateOrDelete, Mutate or DeleteWhere of a
// memstore runs under the lock of the store, so the same calls are refused in it.
// A call handed to lifecycle.Defer runs after the provider returned.
// Lines are path:Type.Method.
func TestGuardNoServiceCallUnderLock(t *testing.T) {
	s := repo(t)
	ifaces := driverInterfaces(t, s)
	engines := engineHelpers(t, s)
	pkgs := s.packages(t, prodFiles(s.files, []string{"providers/"}))

	var sites []site
	for _, p := range pkgs {
		sites = append(sites, lockCallSites(p, ifaces, engines)...)
	}

	checkRatchet(t, "lock_call", sites)
}

func TestNoServiceCallUnderLockFixtures(t *testing.T) {
	s := repo(t)
	ifaces, engines := driverInterfaces(t, s), engineHelpers(t, s)

	pkgFixtures(t, "lockcall", func(pkgs []*goPkg) []site {
		var out []site
		for _, p := range pkgs {
			out = append(out, lockCallSites(p, ifaces, engines)...)
		}

		return out
	})
}

// driverInterfaces maps each services/*/driver import path to the names of
// the interfaces it declares, and internal/outbound to its Client, whose calls
// leave the process.
func driverInterfaces(t *testing.T, s *source) map[string]map[string]bool {
	t.Helper()

	out := map[string]map[string]bool{modulePath + "/internal/outbound": {"Client": true}}

	for _, rel := range prodFiles(s.files, []string{"services/"}) {
		ip := modulePath + "/" + path.Dir(rel)
		if !driverImport.MatchString(ip) {
			continue
		}

		f, err := s.parse(rel)
		if err != nil {
			t.Fatal(err)
		}

		ast.Inspect(f, func(n ast.Node) bool {
			if ts, ok := n.(*ast.TypeSpec); ok {
				if _, isIface := ts.Type.(*ast.InterfaceType); isIface {
					if out[ip] == nil {
						out[ip] = map[string]bool{}
					}

					out[ip][ts.Name.Name] = true
				}
			}

			return true
		})
	}

	return out
}

// engineHelpers maps each services package that wraps an engine to the names
// of its exported functions that take one: a parameter typed as a config
// <X>Engine interface.
func engineHelpers(t *testing.T, s *source) map[string]map[string]bool {
	t.Helper()

	out := map[string]map[string]bool{}

	for _, rel := range prodFiles(s.files, []string{"services/"}) {
		f, err := s.parse(rel)
		if err != nil {
			t.Fatal(err)
		}

		cfg := importName(f, modulePath+"/config")
		if cfg == "" {
			continue
		}

		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || !fn.Name.IsExported() || !takesEngine(fn, cfg) {
				continue
			}

			ip := modulePath + "/" + path.Dir(rel)
			if out[ip] == nil {
				out[ip] = map[string]bool{}
			}

			out[ip][fn.Name.Name] = true
		}
	}

	if len(out) == 0 {
		t.Fatal("no services package has a function that takes a config engine: engineHelpers no longer finds the engine helpers")
	}

	return out
}

func takesEngine(fn *ast.FuncDecl, cfg string) bool {
	return slices.ContainsFunc(fn.Type.Params.List, func(p *ast.Field) bool {
		name, ok := isPkgSel(p.Type, cfg)

		return ok && slices.Contains(engineInterfaces(), name)
	})
}

func lockCallSites(p *goPkg, ifaces, engines map[string]map[string]bool) []site {
	services := serviceFields(p, ifaces)
	calls := callingMethods(p, services, engines)

	var out []site

	for _, recv := range slices.Sorted(maps.Keys(p.methods)) {
		for _, name := range slices.Sorted(maps.Keys(p.methods[recv])) {
			fn := p.methods[recv][name]
			if fn.Body == nil || recvName(fn) == "" {
				continue
			}

			for _, n := range lockedServiceCalls(fn, services[recv], calls[recv], p.outside(fn, engines)) {
				out = append(out, site{key: declKey(p.declFile[fn], fn), pos: p.pos(n)})
			}
		}
	}

	return out
}

// serviceFields returns, per struct type of p, the fields typed as a
// services/*/driver interface or as an interface p declares.
func serviceFields(p *goPkg, ifaces map[string]map[string]bool) map[string]map[string]bool {
	out := map[string]map[string]bool{}

	for name := range p.types {
		f := p.file(name)

		imports := map[string]string{}

		for _, imp := range f.Imports {
			if ip, err := strconv.Unquote(imp.Path.Value); err == nil {
				imports[importName(f, ip)] = ip
			}
		}

		for _, fl := range fields(p.structType(name)) {
			if isServiceType(p, derefType(fl.typ), imports, ifaces) {
				if out[name] == nil {
					out[name] = map[string]bool{}
				}

				out[name][fl.name] = true
			}
		}
	}

	return out
}

func isServiceType(p *goPkg, typ ast.Expr, imports map[string]string, ifaces map[string]map[string]bool) bool {
	switch t := typ.(type) {
	case *ast.Ident:
		if ts := p.types[t.Name]; ts != nil {
			_, ok := ts.Type.(*ast.InterfaceType)

			return ok
		}
	case *ast.SelectorExpr:
		x, ok := t.X.(*ast.Ident)

		return ok && ifaces[imports[x.Name]][t.Sel.Name]
	}

	return false
}

// callingMethods returns, per receiver type, the methods that call a service
// field of the receiver, an engine or the writer Gate, directly or through
// another method of the same receiver (a fixpoint).
func callingMethods(p *goPkg, services, engines map[string]map[string]bool) map[string]map[string]bool {
	out := map[string]map[string]bool{}

	for recv, ms := range p.methods {
		calls := map[string]bool{}

		for changed := true; changed; {
			changed = false

			for name, fn := range ms {
				if calls[name] || fn.Body == nil {
					continue
				}

				if len(serviceCalls(fn.Body, recvName(fn), services[recv], calls, p.outside(fn, engines))) > 0 {
					calls[name], changed = true, true
				}
			}
		}

		out[recv] = calls
	}

	return out
}

// outsideNames is how one function names what it may call besides its
// receiver's fields and methods: the writer Gate and the engines.
type outsideNames struct {
	snapshot string                     // the file's name of internal/snapshot, or ""
	effects  string                     // the file's name of internal/lifecycle, or ""
	helpers  map[string]map[string]bool // the file's name of an engine helper package -> its functions
	engines  map[string]bool            // the locals that hold an engine
}

func (p *goPkg) outside(fn *ast.FuncDecl, engines map[string]map[string]bool) outsideNames {
	f := p.files[p.declFile[fn]]
	o := outsideNames{snapshot: importName(f, modulePath+"/internal/snapshot"), effects: importName(f, modulePath+"/internal/lifecycle"),
		helpers: map[string]map[string]bool{}, engines: map[string]bool{}}

	for ip, funcs := range engines {
		if name := importName(f, ip); name != "" {
			o.helpers[name] = funcs
		}
	}

	ast.Inspect(fn, func(n ast.Node) bool {
		if as, ok := n.(*ast.AssignStmt); ok && len(as.Lhs) == len(as.Rhs) {
			for i, rhs := range as.Rhs {
				if id, ok := as.Lhs[i].(*ast.Ident); ok && isEngineOption(rhs) {
					o.engines[id.Name] = true
				}
			}
		}

		return true
	})

	return o
}

// isEngineOption reports a field that holds an engine: config.Options names
// each one after its interface, as in m.opts.DatabaseEngine.
func isEngineOption(e ast.Expr) bool {
	sel, ok := e.(*ast.SelectorExpr)

	return ok && slices.Contains(engineInterfaces(), sel.Sel.Name)
}

// call reports a call of the writer Gate or of an engine.
func (o outsideNames) call(sel *ast.SelectorExpr) bool { return o.gateCall(sel) || o.engineCall(sel) }

// gateCall reports a call of <snapshot>.Park or of any EnterContext method:
// the writer Gate is reached through a field or option as often as through
// the package. HoldKeys and ShareKey of an idempotency.Keys park as well when
// they have to wait.
func (o outsideNames) gateCall(sel *ast.SelectorExpr) bool {
	switch sel.Sel.Name {
	case "EnterContext", "EnterOwned", "HoldKeys", "ShareKey":
		return true
	}

	name, ok := isPkgSel(sel, o.snapshot)

	return ok && name == "Park"
}

// engineCall reports a call of an engine helper (dbengine.Provision) or of a
// method of the engine itself, through its option or a local that holds it.
func (o outsideNames) engineCall(sel *ast.SelectorExpr) bool {
	if isEngineOption(sel.X) {
		return true
	}

	x, ok := sel.X.(*ast.Ident)

	return ok && (o.engines[x.Name] || o.helpers[x.Name][sel.Sel.Name])
}

// serviceCalls returns the calls in n of recv.<service field>.<method>,
// recv.<method that makes one>, the writer Gate and an engine. A go
// statement's body does not run under the caller's lock and is skipped.
func serviceCalls(n ast.Node, recv string, services, calls map[string]bool, outside outsideNames) []ast.Node {
	var out []ast.Node

	ast.Inspect(n, func(m ast.Node) bool {
		if _, isGo := m.(*ast.GoStmt); isGo {
			return false
		}

		call, ok := m.(*ast.CallExpr)
		if !ok {
			return true
		}

		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}

		// What lifecycle.Defer is given runs when the call is over.
		if name, ok := isPkgSel(sel, outside.effects); ok && name == "Defer" {
			return false
		}

		if outside.call(sel) {
			out = append(out, call)

			return true
		}

		if recv == "" || recv == "_" {
			return true
		}

		switch x := sel.X.(type) {
		case *ast.Ident:
			if x.Name == recv && calls[sel.Sel.Name] {
				out = append(out, call)
			}
		case *ast.SelectorExpr:
			if id, ok := x.X.(*ast.Ident); ok && id.Name == recv && services[x.Sel.Name] {
				out = append(out, call)
			}
		}

		return true
	})

	return out
}

// lockedServiceCalls returns the service calls made while fn holds a lock it
// took with a top-level <x>.Lock() or RLock(): the receiver's mutex or the
// mutex of a value the method holds. An Unlock inside a nested block ends
// the lock for the rest of that block only.
func lockedServiceCalls(fn *ast.FuncDecl, services, calls map[string]bool, outside outsideNames) []ast.Node {
	w := lockWalk{recv: recvName(fn), services: services, calls: calls, outside: outside}

	locked, unlockDeferred := "", false

	for _, st := range fn.Body.List {
		if mu, op := lockOp(st); mu != "" {
			unlockDeferred = unlockDeferred || op == "defer" && mu == locked
			locked = nextLock(locked, mu, op)

			continue
		}

		// Deferred calls run in reverse order, so a function deferred before
		// the unlock runs after it.
		if !unlockDeferred && defersFunc(st) {
			continue
		}

		if locked != "" {
			w.stmt(st, locked)
		}
	}

	for _, body := range storeCallbacks(fn.Body) {
		for _, n := range serviceCalls(body, w.recv, services, calls, outside) {
			if !slices.Contains(w.out, n) {
				w.out = append(w.out, n)
			}
		}
	}

	return w.out
}

// defersFunc reports a defer of a function literal.
func defersFunc(st ast.Stmt) bool {
	d, ok := st.(*ast.DeferStmt)
	if !ok {
		return false
	}

	_, ok = d.Call.Fun.(*ast.FuncLit)

	return ok
}

// storeCallbacks returns the bodies of the functions n gives to a memstore
// method that calls them under the store's lock.
func storeCallbacks(n ast.Node) []ast.Node {
	var out []ast.Node

	ast.Inspect(n, func(m ast.Node) bool {
		call, ok := m.(*ast.CallExpr)
		if !ok {
			return true
		}

		if sel, ok := call.Fun.(*ast.SelectorExpr); ok && slices.Contains(lockedStoreMethods(), sel.Sel.Name) {
			for _, a := range call.Args {
				if lit, ok := a.(*ast.FuncLit); ok {
					out = append(out, lit.Body)
				}
			}
		}

		return true
	})

	return out
}

func lockedStoreMethods() []string {
	return []string{"Update", "UpdateOrDelete", "Mutate", "DeleteWhere"}
}

// nextLock returns the mutex held after a lock statement.
func nextLock(locked, mu, op string) string {
	switch {
	case locked == "" && (op == "Lock" || op == "RLock"):
		return mu
	case locked == mu && (op == "Unlock" || op == "RUnlock"):
		return ""
	}

	return locked
}

type lockWalk struct {
	recv            string
	services, calls map[string]bool
	outside         outsideNames
	out             []ast.Node
}

// block walks a nested statement list while the lock is held.
func (w *lockWalk) block(list []ast.Stmt, locked string) {
	for _, st := range list {
		if mu, op := lockOp(st); mu != "" {
			if locked = nextLock(locked, mu, op); locked == "" {
				return
			}

			continue
		}

		w.stmt(st, locked)
	}
}

// stmt collects the service calls of one statement run under the lock.
func (w *lockWalk) stmt(st ast.Stmt, locked string) {
	calls := func(n ast.Node) {
		if n != nil {
			w.out = append(w.out, serviceCalls(n, w.recv, w.services, w.calls, w.outside)...)
		}
	}

	switch s := st.(type) {
	case *ast.BlockStmt:
		w.block(s.List, locked)
	case *ast.IfStmt:
		calls(s.Init)
		calls(s.Cond)
		w.block(s.Body.List, locked)

		if s.Else != nil {
			w.stmt(s.Else, locked)
		}
	case *ast.ForStmt:
		calls(s.Init)
		calls(s.Cond)
		calls(s.Post)
		w.block(s.Body.List, locked)
	case *ast.RangeStmt:
		calls(s.X)
		w.block(s.Body.List, locked)
	case *ast.SwitchStmt:
		calls(s.Init)
		calls(s.Tag)
		w.clauses(s.Body, locked)
	case *ast.TypeSwitchStmt:
		calls(s.Init)
		calls(s.Assign)
		w.clauses(s.Body, locked)
	case *ast.SelectStmt:
		w.clauses(s.Body, locked)
	default:
		calls(st)
	}
}

func (w *lockWalk) clauses(body *ast.BlockStmt, locked string) {
	for _, c := range body.List {
		switch cl := c.(type) {
		case *ast.CaseClause:
			w.block(cl.Body, locked)
		case *ast.CommClause:
			w.block(cl.Body, locked)
		}
	}
}

// lockOp reports a top-level <x>.Lock/RLock/Unlock/RUnlock statement, where
// <x> is the receiver, a local or a field chain such as m.mu or b.versionsMu,
// with <x> rendered as text; op is "defer" for a deferred Unlock, which keeps
// the lock to the end.
func lockOp(st ast.Stmt) (string, string) {
	var (
		call     *ast.CallExpr
		deferred bool
	)

	switch s := st.(type) {
	case *ast.ExprStmt:
		call, _ = s.X.(*ast.CallExpr)
	case *ast.DeferStmt:
		call, deferred = s.Call, true
	}

	if call == nil || len(call.Args) != 0 {
		return "", ""
	}

	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return "", ""
	}

	base, names := selectorChain(sel.X)
	if base == "" {
		return "", ""
	}

	mu := strings.Join(append([]string{base}, names...), ".")

	switch op := sel.Sel.Name; {
	case deferred && (op == "Unlock" || op == "RUnlock"):
		return mu, "defer"
	case !deferred && (op == "Lock" || op == "RLock" || op == "Unlock" || op == "RUnlock"):
		return mu, op
	}

	return "", ""
}
