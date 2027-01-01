package archguard

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

// TestGuardHandlersWriteNoRules keeps the rules of a service in its provider.
// In a handler package (server/<cloud>/<svc>, server/grpc/<svc> and the
// packages below them) it counts every place that
//   - refuses a request on its own: an error created with an
//     invalid-argument, not-found, already-exists, failed-precondition or
//     quota meaning (a cerrors or gRPC code, HTTP 400, 404, 409, 412, 413 or
//     422, a wire code such as "ValidationException", an error type, a new
//     plain error, or the text a validate... or check... function returns);
//   - fills in a default: a constant given to a value that is unset.
//
// Translation does not count: a failed decode (a negative page token or size
// in a decoding function included), an error or a stored failure the driver
// returned, a parser's syntax error, an operation group the driver lacks, and
// the answer to an unknown route, method or operation. The condition decides,
// never the wording. A helper that builds or writes such an error, always or
// when an argument is wrong, counts where it is called.
// Ratchet testdata/handler_rules.txt, keyed by package directory: moving code
// between files of a package changes nothing.
func TestGuardHandlersWriteNoRules(t *testing.T) {
	s := repo(t)

	checkRatchetClasses(t, "handler_rules", handlerRuleSites(s.packages(t, prodFiles(s.files, []string{"server/"}))), classDebt)
}

func TestHandlersWriteNoRulesFixtures(t *testing.T) {
	pkgFixtures(t, "handler_rules", handlerRuleSites)
}

// isHandlerPkg reports whether dir is a handler package. The cloud root
// packages hold the gates and the wiring.
func isHandlerPkg(dir string) bool {
	return hasAnyPrefix(dir, serverCloudScope()) && strings.Count(dir, "/") >= 2
}

// handlerRuleSites returns a site, keyed by package directory, for every rule
// a handler package of pkgs writes.
func handlerRuleSites(pkgs []*goPkg) []site {
	type held struct {
		site
		by *ast.FuncDecl // the helper whose callers hold the rule
	}

	var all []held

	called := map[*ast.FuncDecl]bool{}

	for _, s := range ruleScans(pkgs) {
		if !isHandlerPkg(s.p.dir) {
			continue
		}

		for _, fn := range s.fns {
			fn.eachMakerCall(func(d *ast.FuncDecl) { called[d] = true })
			fn.sites(func(_ ruleKind, n ast.Node, _ []ast.Node) {
				if call, ok := n.(*ast.CallExpr); ok {
					if _, d := fn.callee(call); d != nil {
						called[d] = true
					}
				}

				all = append(all, held{site{key: s.p.dir, pos: s.p.pos(n)}, fn.heldByCallers(n)})
			})
		}
	}

	var out []site

	for _, h := range all {
		if h.by == nil || !called[h.by] {
			out = append(out, h.site)
		}
	}

	return out
}

// TestHandlerRulesGrowth proves a range check, a parent check or a default
// added to a handler that already holds a rule fails, and a decode error, a
// mapped driver error and a new route do not.
func TestHandlerRulesGrowth(t *testing.T) {
	const before = `package topics

import (
	"net/http"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

func (h *Handler) create(w http.ResponseWriter, r *http.Request, name string) {
	if len(name) < 3 {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "the name is too short")
		return
	}
	// here
}
`

	for name, tc := range map[string]struct{ add, want string }{
		"range-check": {`if t.Retention > 7 { gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "at most 7 days")) }`,
			"it holds 2 sites"},
		"parent-check": {`if h.parents[name] == nil { gcprest.WriteError(w, http.StatusNotFound, "notFound", "no parent") }`,
			"it holds 2 sites"},
		"default": {`if t.Tier == "" { t.Tier = "STANDARD" }`, "it holds 2 sites"},
		"decode": {`if err := json.Unmarshal(b, &t); err != nil { gcprest.WriteError(w, http.StatusBadRequest, "invalid", "bad JSON") }`,
			""},
		"driver-error":  {`if err := h.db.Create(t); cerrors.IsAlreadyExists(err) { gcprest.WriteError(w, 409, "duplicate", "exists") }`, ""},
		"driver-detail": {`if used, ok := cerrors.DetailOf[driver.InUse](err); ok { gcprest.WriteError(w, 409, "inUse", used.By) }`, ""},
		"other-lookup":  {`if by, ok := h.holders.Get(name); ok { gcprest.WriteError(w, 409, "inUse", by) }`, "it holds 2 sites"},
		"route":         {`if r.Method != http.MethodPost { gcprest.WriteError(w, http.StatusNotFound, "notFound", name) }`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			checkGrowth(t, "handler_rules", "server/gcp/topics", before, strings.Replace(before, "// here", tc.add, 1), tc.want, handlerRuleSites)
		})
	}
}

// TestHandlerRulesMove proves that renaming a handler file, or moving a rule
// to another file of its package, changes no ratchet line.
func TestHandlerRulesMove(t *testing.T) {
	const (
		head = "package topics\n"
		rule = `func check(t *topic) error {
	if t.Size > 7 {
		return cerrors.New(cerrors.InvalidArgument, "at most 7")
	}

	return nil
}
`
		more = `func other(t *topic) error {
	if t.Size < 2 {
		return cerrors.New(cerrors.InvalidArgument, "at least 2")
	}

	return nil
}
`
		imp = "import cerrors \"github.com/stackshy/cloudemu/v2/errors\"\n"
	)

	lines := []ratchetLine{{Path: "server/gcp/topics", Class: classDebt, Issue: "G1", Note: "x", Count: 2}}

	for name, files := range map[string]map[string]string{
		"before":  {"topic.go": head + imp + rule + more},
		"renamed": {"topic_rules.go": head + imp + rule + more},
		"split":   {"topic.go": head + imp + rule, "size.go": head + imp + more},
	} {
		t.Run(name, func(t *testing.T) {
			fset, parsed := token.NewFileSet(), map[string]*ast.File{}

			for file, src := range files {
				rel := "server/gcp/topics/" + file

				f, err := parser.ParseFile(fset, rel, src, parser.SkipObjectResolution)
				if err != nil {
					t.Fatal(err)
				}

				parsed[rel] = f
			}

			sites := handlerRuleSites([]*goPkg{newGoPkg(fset, "server/gcp/topics", parsed)})
			if problems, _ := compareRatchet("handler_rules", lines, sites); len(sites) != 2 || len(problems) != 0 {
				t.Fatalf("%d sites, problems = %q, want 2 sites and no problem", len(sites), problems)
			}
		})
	}
}
