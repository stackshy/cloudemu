package archguard

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// gateStages are the stages of the gate chain every listener runs, in
// order.
func gateStages() []string {
	return []string{"authenticate", "scope", "authorize", "parent", "lock", "audit"}
}

// servetestFile declares the listeners serve can start (the servetest.Cloud
// constants, the keys of serve's endpoints file).
const servetestFile = "internal/servetest/servetest.go"

// TestGuardEveryListenerRunsEveryStage keeps one gate chain for every cloud:
// each listener serve can start (a servetest.Cloud constant) has a line in
// testdata/gate_stages.txt for each stage of the contract (authenticate,
// scope, authorize, parent, lock, audit), keyed <listener>:<stage>. A stage
// line names the function that runs the stage, which must be declared in a
// non-test file of that package and used there outside its own declaration. A
// stage that does nothing says so after the function, "no-op: <why>": a row of
// the Deferrals table for authorize and audit, or that the cloud has no locks;
// a missing stage is a debt line of an open issue. A new listener without
// its lines, a stage whose function is gone or no longer wired, and a new
// debt line fail.
func TestGuardEveryListenerRunsEveryStage(t *testing.T) {
	s := repo(t)

	f, err := s.parse(servetestFile)
	if err != nil {
		t.Fatal(err)
	}

	checkRatchetClasses(t, "gate_stages", listenerStageSites(f), classDebt, classStage)

	lines, err := readRatchet("testdata/gate_stages.txt")
	if err != nil {
		t.Fatal(err)
	}

	deferrals, err := servetest.Deferrals()
	if err != nil {
		t.Fatal(err)
	}

	pkgs := map[string]*goPkg{}

	for _, l := range lines {
		if l.Class != classStage {
			continue
		}

		runs, reason, _ := strings.Cut(l.Note, " ")
		if msg := badStageReason(l.Path, reason, deferrals); msg != "" {
			t.Errorf("testdata/gate_stages.txt:%d: %s: %s", l.Line, l.Path, msg)
		}

		dir, fn, _ := strings.Cut(runs, ".")
		if _, seen := pkgs[dir]; !seen {
			pkgs[dir] = nil

			for _, p := range s.packages(t, prodFiles(s.files, []string{dir + "/"})) {
				if p.dir == dir {
					pkgs[dir] = p
				}
			}
		}

		if msg := stageWired(pkgs[dir], fn); msg != "" {
			t.Errorf("testdata/gate_stages.txt:%d: %s: %s %s. A listener runs every gate stage: wire the "+
				"stage back, or name the function that runs it now", l.Line, l.Path, l.Note, msg)
		}
	}
}

// noLocks is the reason of a lock stage of a cloud that has none.
const noLocks = "no-op: the cloud has no management locks"

// badStageReason returns what is wrong with the text after the function of a
// stage line, "" when nothing is: there is none, or it says why the stage of
// site does nothing.
func badStageReason(site, reason string, deferrals []servetest.Deferral) string {
	if reason == "" {
		return ""
	}

	id, ok := strings.CutPrefix(reason, "no-op: ")
	if !ok {
		return "the text after the function must be \"no-op: <why>\""
	}

	if strings.HasSuffix(site, ":lock") {
		if reason != noLocks {
			return "a lock stage does nothing only for a cloud without locks: write \"" + noLocks + "\""
		}

		return ""
	}

	if !slices.ContainsFunc(deferrals, func(d servetest.Deferral) bool { return d.ID == id }) {
		return id + " is no row of the Deferrals table"
	}

	return ""
}

// listenerStageSites returns a site <listener>:<stage> for every
// servetest.Cloud constant of f and every gate stage.
func listenerStageSites(f *ast.File) []site {
	var out []site

	for _, d := range f.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}

		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if id, isIdent := vs.Type.(*ast.Ident); !ok || !isIdent || id.Name != "Cloud" {
				continue
			}

			for _, v := range vs.Values {
				name, ok := stringLit(v)
				if !ok {
					continue
				}

				for _, stage := range gateStages() {
					out = append(out, site{key: name + ":" + stage, pos: servetestFile + ": listener " + name +
						" has no " + stage + " line in testdata/gate_stages.txt"})
				}
			}
		}
	}

	return out
}

// stageWired returns "" when fn (Func or Type.Method) is declared in p and
// used in p outside its own declaration, else what is wrong.
func stageWired(p *goPkg, fn string) string {
	if p == nil {
		return "names a package with no non-test Go files"
	}

	typ, name, isMethod := strings.Cut(fn, ".")
	if !isMethod {
		name, typ = typ, ""
	}

	decl := p.funcs[name]
	if isMethod {
		decl = p.methods[typ][name]
	}

	if decl == nil {
		return "is not declared in " + p.dir
	}

	for rel, f := range p.files {
		used := false

		ast.Inspect(f, func(n ast.Node) bool {
			if used {
				return false
			}

			if id, ok := n.(*ast.Ident); ok && id.Name == name && (rel != p.declFile[decl] || !within(id, decl)) {
				used = true
			}

			return true
		})

		if used {
			return ""
		}
	}

	return "is declared but never used in " + p.dir + ", so no listener runs it"
}

func within(n, outer ast.Node) bool { return n.Pos() >= outer.Pos() && n.End() <= outer.End() }

// TestEveryListenerRunsEveryStageFixtures checks the listener list and the
// wiring check on made-up sources: two listeners give twelve sites, and a
// stage function is wired only when something outside its declaration uses
// it.
func TestEveryListenerRunsEveryStageFixtures(t *testing.T) {
	fset := token.NewFileSet()

	clouds, err := parser.ParseFile(fset, "servetest.go",
		"package servetest\ntype Cloud string\nconst (\n\tA Cloud = \"aws\"\n\tB Cloud = \"oci\"\n)\nconst other = \"x\"\n", 0)
	if err != nil {
		t.Fatal(err)
	}

	gate, err := parser.ParseFile(fset, "server/aws/gate.go", "package aws\nfunc newAuthGate() {}\n"+
		"func unwired() { unwired() }\ntype g struct{}\nfunc (g) authorize() {}\nfunc New() { newAuthGate(); var x g; x.authorize() }\n", 0)
	if err != nil {
		t.Fatal(err)
	}

	var keys []string
	for _, st := range listenerStageSites(clouds) {
		keys = append(keys, st.key)
	}

	if len(keys) != 12 || keys[0] != "aws:authenticate" || keys[11] != "oci:audit" {
		t.Fatalf("sites = %v, want the six stages of aws and oci", keys)
	}

	p := newGoPkg(fset, "server/aws", map[string]*ast.File{"server/aws/gate.go": gate})

	for fn, want := range map[string]string{"newAuthGate": "", "g.authorize": "", "unwired": "never used",
		"gone": "not declared", "g.gone": "not declared"} {
		if got := stageWired(p, fn); (want == "" && got != "") || !strings.Contains(got, want) {
			t.Errorf("stageWired(%s) = %q, want %q", fn, got, want)
		}
	}

	rows := []servetest.Deferral{{ID: "D1-def-x"}}

	for _, c := range []struct {
		site, reason string
		bad          bool
	}{
		{"a:scope", "", false},
		{"a:audit", "no-op: D1-def-x", false},
		{"a:audit", "no-op: D1-def-y", true},
		{"a:audit", "nothing to do", true},
		{"a:lock", noLocks, false},
		{"a:lock", "no-op: D1-def-x", true},
	} {
		if got := badStageReason(c.site, c.reason, rows); (got != "") != c.bad {
			t.Errorf("badStageReason(%s, %q) = %q, bad = %v", c.site, c.reason, got, c.bad)
		}
	}

	if got := stageWired(nil, "x"); !strings.Contains(got, "no non-test Go files") {
		t.Errorf("stageWired on a missing package = %q", got)
	}
}

// TestGuardHandlersRunNoGateStage keeps the gate stages out of the handlers:
// in a handler package under server/{aws,azure,gcp,oci,openshift}/<svc> or
// server/grpc/<svc> (the cloud root packages hold the gates), no declaration
// uses http.StatusUnauthorized or http.StatusForbidden or passes 401 or 403 to
// a call, or makes a cerrors.Unauthenticated error (its own authenticate or
// authorize check), reads the Authorization,
// X-Amz-Security-Token or X-Amz-Signature value other than to route on the
// credential scope (awsquery.CredentialScopeService), names a lock or
// compartment checker (its own lock or parent check), or records an audit
// event (RecordEvent, RecordActivityLogEvent). A handler returns a cerrors
// code from the provider and the codec maps it. Ratchet
// testdata/handler_gate_stages.txt, keyed path:Func.
func TestGuardHandlersRunNoGateStage(t *testing.T) {
	s := repo(t)

	var files []string

	for _, rel := range prodFiles(s.files, serverCloudScope()) {
		if strings.Count(path.Dir(rel), "/") >= 2 {
			files = append(files, rel)
		}
	}

	checkRatchet(t, "handler_gate_stages", s.ruleSites(t, files, "", gateStageSites))
}

func TestHandlersRunNoGateStageFixtures(t *testing.T) {
	checkFixtures(t, "handler_gate_stages", gateStageSites)
}

// credentialHeaders are the request values that carry a caller's
// credentials.
func credentialHeaders() []string {
	return []string{"authorization", "x-amz-security-token", "x-amz-signature"}
}

// gateStageSites returns every node of f that runs a gate stage itself.
func gateStageSites(fset *token.FileSet, rel string, f *ast.File) []site {
	httpName, cerrorsName := importName(f, "net/http"), importName(f, cerrorsImport)

	routing := map[ast.Node]bool{} // credential reads that only pick the route

	ast.Inspect(f, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok && typeName(call.Fun) == "CredentialScopeService" {
			for _, a := range call.Args {
				routing[a] = true
			}
		}

		return true
	})

	return declSites(fset, rel, f, func(n ast.Node, _ ast.Decl) bool {
		switch n := n.(type) {
		case *ast.SelectorExpr:
			name, ok := isPkgSel(n, httpName)

			return ok && (name == "StatusUnauthorized" || name == "StatusForbidden")
		case *ast.CallExpr:
			return !routing[n] && (stageCall(n) || makesRefusal(n, cerrorsName))
		case *ast.IndexExpr:
			return readsCredentialHeader(n)
		case *ast.Ident:
			name := strings.ToLower(n.Name)

			return strings.Contains(name, "lockchecker") || strings.Contains(name, "compartmentchecker")
		}

		return false
	})
}

// stageCall reports whether call passes 401 or 403, reads a credential value
// (Get or Values with a credential header name) or records an audit event.
func stageCall(call *ast.CallExpr) bool {
	for _, a := range call.Args {
		if lit, ok := a.(*ast.BasicLit); ok && lit.Kind == token.INT && (lit.Value == "401" || lit.Value == "403") {
			return true
		}
	}

	switch typeName(call.Fun) {
	case "RecordEvent", "RecordActivityLogEvent":
		return true
	case "Get", "Values":
		if len(call.Args) == 1 {
			v, ok := stringLit(call.Args[0])

			return ok && slices.Contains(credentialHeaders(), strings.ToLower(v))
		}
	}

	return false
}

// makesRefusal reports a cerrors constructor called with Unauthenticated.
func makesRefusal(call *ast.CallExpr, cerrorsName string) bool {
	if name, ok := isPkgSel(call.Fun, cerrorsName); !ok || !strings.HasPrefix(name, "New") || len(call.Args) == 0 {
		return false
	}

	code, ok := isPkgSel(call.Args[0], cerrorsName)

	return ok && code == "Unauthenticated"
}

// readsCredentialHeader reports a Header[...] read of a credential value.
func readsCredentialHeader(x *ast.IndexExpr) bool {
	v, ok := stringLit(x.Index)

	return ok && typeName(x.X) == "Header" && slices.Contains(credentialHeaders(), strings.ToLower(v))
}
