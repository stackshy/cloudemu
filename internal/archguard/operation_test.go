package archguard

import (
	"go/ast"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/driverscan"
)

// opDriverImport is the operations contract: records come from the
// operation stage or from a provider whose driver returns an operation.
const opDriverImport = modulePath + "/services/operations/driver"

const (
	interceptImport = modulePath + "/features/intercept"

	// slotOwner is the one file that puts an operation slot in a request.
	slotOwner = "server/pipeline.go"

	// slotFiller is the package whose operation stage fills it.
	slotFiller = "features/intercept/"
)

// operationStoreScope is every layer where a store of operation records may
// hide.
func operationStoreScope() []string {
	return []string{"server/", "providers/", "services/", "features/", "internal/"}
}

// TestGuardOperationStores keeps operation records in one place, the
// registry in providers/operations: (a) no struct field or package variable
// outside it is a map or memstore.Store whose element type is named
// *Operation, *Op, *WorkRequest, *opRec, *operationRec or *persistedOp
// (operation, op and workRequest included), and no struct field named ops,
// operations or workRequests or ending in Ops, Operations or WorkRequests
// holds one; resource models that are real product resources are allow
// lines; (b) no server/** file names
// opdriver.Recorder, opdriver.Store or opdriver.Start. Lines are
// path:Type.field or path:var.name.
func TestGuardOperationStores(t *testing.T) {
	s := repo(t)
	files := prodFiles(s.files, operationStoreScope(), append([]string{"providers/operations/"}, testSupport()...)...)

	checkRatchetClasses(t, "operation_store", s.ruleSites(t, files, "", operationStoreSites), classAllow)
}

func TestOperationStoresFixtures(t *testing.T) {
	checkFixtures(t, "opstore", operationStoreSites)
}

func operationStoreSites(fset *token.FileSet, rel string, f *ast.File) []site {
	var out []site

	add := func(key, name string, typ ast.Expr, n ast.Node) {
		if elem, ok := storeElem(f, typ); ok && (isOperationName(typeName(derefType(elem))) || isOperationStoreName(name)) {
			out = append(out, site{key: rel + ":" + key, pos: position(fset, n)})
		}
	}

	for _, d := range f.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok {
			continue
		}

		for _, spec := range gd.Specs {
			switch sp := spec.(type) {
			case *ast.TypeSpec:
				st, ok := sp.Type.(*ast.StructType)
				if !ok {
					continue
				}

				for _, fl := range fields(st) {
					add(sp.Name.Name+"."+fl.name, fl.name, fl.typ, fl.node)
				}
			case *ast.ValueSpec:
				for i, id := range sp.Names {
					typ := sp.Type
					if typ == nil && i < len(sp.Values) {
						typ = valueType(sp.Values[i])
					}

					add("var."+id.Name, "", typ, id)
				}
			}
		}
	}

	if strings.HasPrefix(rel, "server/") {
		out = append(out, recorderUses(fset, rel, f)...)
	}

	return out
}

// storeElem returns the element type of a map (the innermost value of a
// nested map) or a memstore.Store.
func storeElem(f *ast.File, typ ast.Expr) (ast.Expr, bool) {
	if typ == nil {
		return nil, false
	}

	if elem, ok := isMemstore(f, typ); ok {
		return elem, true
	}

	m, ok := derefType(typ).(*ast.MapType)
	if !ok {
		return nil, false
	}

	if inner, ok := storeElem(f, m.Value); ok {
		return inner, true
	}

	return m.Value, true
}

// valueType returns the type of a make(T, ...) call or a T{...} literal.
func valueType(e ast.Expr) ast.Expr {
	switch x := e.(type) {
	case *ast.CallExpr:
		if id, ok := x.Fun.(*ast.Ident); ok && id.Name == "make" && len(x.Args) > 0 {
			return x.Args[0]
		}
	case *ast.CompositeLit:
		return x.Type
	case *ast.UnaryExpr:
		return valueType(x.X)
	}

	return nil
}

// isOperationName reports whether a stored type name is an operation
// record.
func isOperationName(name string) bool {
	for _, s := range []string{"Operation", "Op", "WorkRequest", "opRec", "operationRec", "persistedOp"} {
		if strings.HasSuffix(name, s) || name == strings.ToLower(s[:1])+s[1:] {
			return true
		}
	}

	return false
}

// isOperationStoreName reports whether a field or variable is named as a
// store of operations: ops, operations, workRequests or a name ending in
// Ops, Operations or WorkRequests.
func isOperationStoreName(name string) bool {
	for _, s := range []string{"Ops", "Operations", "WorkRequests"} {
		if strings.HasSuffix(name, s) || name == strings.ToLower(s[:1])+s[1:] {
			return true
		}
	}

	return false
}

// recorderUses returns the places a server file names opdriver.Recorder,
// opdriver.Store or opdriver.Start: records come from the operation stage, never a handler.
func recorderUses(fset *token.FileSet, rel string, f *ast.File) []site {
	op := importName(f, opDriverImport)
	if op == "" {
		return nil
	}

	return declSites(fset, rel, f, func(n ast.Node, _ ast.Decl) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return false
		}

		name, _ := isPkgSel(sel, op)

		return name == "Recorder" || name == "Store" || name == "Start"
	})
}

// TestGuardOperationSlotSites keeps the operation slot the only channel from
// the operation stage to a handler's codec: opdriver.WithSlot is called only
// where the server dispatches a request, and Slot.Fill only by the stage.
func TestGuardOperationSlotSites(t *testing.T) {
	s := repo(t)
	files := prodFiles(s.files, []string{""}, "services/operations/driver/")

	for _, st := range s.ruleSites(t, files, opDriverImport, slotSites) {
		t.Errorf("%s: %s: opdriver.WithSlot belongs to %s and Slot.Fill to %s", st.pos, st.key, slotOwner, slotFiller)
	}

	// The rule has something to hold on to: the pipeline makes the slot.
	b, err := s.read(slotOwner)
	if err != nil || !strings.Contains(string(b), "opdriver.WithSlot(") {
		t.Errorf("%s no longer calls opdriver.WithSlot (%v): name the file that does", slotOwner, err)
	}
}

func TestOperationSlotSitesFixtures(t *testing.T) {
	checkFixtures(t, "opslot", slotSites)
}

func slotSites(fset *token.FileSet, rel string, f *ast.File) []site {
	op := importName(f, opDriverImport)
	if op == "" {
		return nil
	}

	return declSites(fset, rel, f, func(n ast.Node, _ ast.Decl) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return false
		}

		if name, _ := isPkgSel(sel, op); name == "WithSlot" {
			return rel != slotOwner
		}

		return sel.Sel.Name == "Fill" && !strings.HasPrefix(rel, slotFiller)
	})
}

// TestGuardOperationMarkersNotPathP fails a //cloudemu:operation marker on a
// method that returns its operation: the provider records that one itself, so
// the stage would record it twice.
func TestGuardOperationMarkersNotPathP(t *testing.T) {
	s := repo(t)
	files := prodFiles(s.files, []string{"providers/", slotFiller})

	for _, st := range s.ruleSites(t, files, operationMarker, markedPathP) {
		t.Errorf("%s: %s returns its operation, which the provider records: remove %s", st.pos, st.key, operationMarker)
	}
}

func TestOperationMarkersNotPathPFixtures(t *testing.T) {
	checkFixtures(t, "oppathp", markedPathP)
}

const operationMarker = "//cloudemu:" + driverscan.MarkerOperation

func markedPathP(fset *token.FileSet, rel string, f *ast.File) []site {
	var out []site

	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Type.Results == nil || !hasOperationMarker(fn.Doc) {
			continue
		}

		if slices.ContainsFunc(fn.Type.Results.List, func(r *ast.Field) bool { return holdsOperation(r.Type) }) {
			out = append(out, site{key: declKey(rel, d), pos: position(fset, fn)})
		}
	}

	return out
}

func hasOperationMarker(doc *ast.CommentGroup) bool {
	return doc != nil && slices.ContainsFunc(doc.List, func(c *ast.Comment) bool {
		kind, _, _ := strings.Cut(c.Text, " ")

		return kind == operationMarker
	})
}

// holdsOperation reports whether a type names an Operation of any package.
func holdsOperation(typ ast.Expr) bool {
	found := false

	ast.Inspect(typ, func(n ast.Node) bool {
		id, ok := n.(*ast.Ident)
		found = found || (ok && id.Name == "Operation")

		return !found
	})

	return found
}

// TestGuardOperationMarkersHaveRecorder fails a factory that builds the API of
// a package with //cloudemu:operation markers on a chain without a registry:
// the markers would record nothing. The chain is a variable of the same
// function, set from intercept.New with an intercept.WithOperations option.
// Lines are factory files, one site each.
func TestGuardOperationMarkersHaveRecorder(t *testing.T) {
	s := repo(t)

	checkRatchetClasses(t, "operation_recorder",
		s.ruleSites(t, prodFiles(s.files, []string{""}), ".NewAPI(", unrecordedMarkers(t, s.root)), classAllow)
}

// TestOperationMarkersHaveRecorderFixture: the fixture factory builds a marked
// package with, among others, a chain that records nothing. That is one
// finding, however many of its calls are wrong.
func TestOperationMarkersHaveRecorderFixture(t *testing.T) {
	checkFixtures(t, "oprecorder", unrecordedMarkers(t, repo(t).root))
}

// unrecordedMarkers returns the first <pkg>.NewAPI call of a file that wires a
// marked package on a chain without a registry.
func unrecordedMarkers(t *testing.T, root string) func(*token.FileSet, string, *ast.File) []site {
	t.Helper()

	marked := map[string]bool{}

	isMarked := func(dir string) bool {
		if m, seen := marked[dir]; seen {
			return m
		}

		list, err := driverscan.OperationMarkers(filepath.Join(root, filepath.FromSlash(dir)))
		if err != nil {
			t.Fatal(err)
		}

		marked[dir] = len(list) > 0

		return marked[dir]
	}

	return func(fset *token.FileSet, rel string, f *ast.File) []site {
		for _, d := range f.Decls {
			var bad ast.Node

			ast.Inspect(d, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok || bad != nil {
					return bad == nil
				}

				if dir, ok := newAPIPackage(f, call); ok && isMarked(dir) && !recordingChain(f, d, call.Args[1]) {
					bad = call
				}

				return true
			})

			if bad != nil {
				return []site{{key: rel, pos: position(fset, bad)}}
			}
		}

		return nil
	}
}

// newAPIPackage returns the repo directory of the package whose NewAPI call
// is.
func newAPIPackage(f *ast.File, call *ast.CallExpr) (string, bool) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "NewAPI" || len(call.Args) != 3 { // mock, chain, native
		return "", false
	}

	pkg, ok := sel.X.(*ast.Ident)
	if !ok {
		return "", false
	}

	return strings.CutPrefix(driverscan.ImportAliases(f)[pkg.Name], modulePath+"/")
}

// recordingChain reports whether chain is a variable that every assignment in
// d sets from intercept.New with an intercept.WithOperations option.
func recordingChain(f *ast.File, d ast.Decl, chain ast.Expr) bool {
	id, ok := chain.(*ast.Ident)
	if !ok {
		return false
	}

	found, records := false, true

	ast.Inspect(d, func(n ast.Node) bool {
		as, ok := n.(*ast.AssignStmt)
		if !ok {
			return true
		}

		for i, lhs := range as.Lhs {
			if v, ok := lhs.(*ast.Ident); ok && v.Name == id.Name && i < len(as.Rhs) {
				found, records = true, records && withOperations(f, as.Rhs[i])
			}
		}

		return true
	})

	return found && records
}

// withOperations reports whether e is intercept.New(..., intercept.WithOperations(...)).
func withOperations(f *ast.File, e ast.Expr) bool {
	pkg := importName(f, interceptImport)

	isCall := func(e ast.Expr, name string) (*ast.CallExpr, bool) {
		call, ok := e.(*ast.CallExpr)
		if !ok {
			return nil, false
		}

		got, ok := isPkgSel(call.Fun, pkg)

		return call, ok && got == name
	}

	call, ok := isCall(e, "New")

	return ok && slices.ContainsFunc(call.Args, func(a ast.Expr) bool {
		_, ok := isCall(a, "WithOperations")

		return ok
	})
}

// The files that own the Azure operation protocol: the codec writes the
// headers, the operations handler serves the URLs in them.
const (
	azureAsyncCodec = "server/wire/azurearm/operation.go"
	azurePollRoutes = "server/azure/operations/"
)

// TestGuardAzureAsyncHeaders keeps the headers of an accepted ARM call in the
// codec, which writes them from the operation's record.
func TestGuardAzureAsyncHeaders(t *testing.T) {
	s := repo(t)
	files := prodFiles(s.files, []string{"server/azure/", "server/wire/azurearm/"}, azureAsyncCodec)

	for _, st := range s.ruleSites(t, files, "", azureAsyncHeaders) {
		t.Errorf("%s: %s names an async operation header: call azurearm.AcceptAsync", st.pos, st.key)
	}

	b, err := s.read(azureAsyncCodec)
	if err != nil || !strings.Contains(string(b), `"Azure-AsyncOperation"`) {
		t.Errorf("%s no longer writes Azure-AsyncOperation (%v): name the file that does", azureAsyncCodec, err)
	}
}

func TestAzureAsyncHeadersFixtures(t *testing.T) {
	checkFixtures(t, "azureasync", azureAsyncHeaders)
}

func azureAsyncHeaders(fset *token.FileSet, rel string, f *ast.File) []site {
	return declSites(fset, rel, f, func(n ast.Node, _ ast.Decl) bool {
		return literalMatches(n, func(s string) bool { return s == "azure-asyncoperation" || s == "operation-location" })
	})
}

// TestGuardAzureOperationPolls keeps the poll URLs in the operations handler:
// no other handler knows their path segments. The role catalog of the iam
// package names them in the actions of built-in roles.
func TestGuardAzureOperationPolls(t *testing.T) {
	s := repo(t)
	files := prodFiles(s.files, []string{"server/azure/", "server/wire/azurearm/"},
		azureAsyncCodec, azurePollRoutes, "server/azure/iam/builtins")

	for _, st := range s.ruleSites(t, files, "", azurePollSegments) {
		t.Errorf("%s: %s names an operation poll path: %s serves those from the operation records", st.pos, st.key, azurePollRoutes)
	}
}

func TestAzureOperationPollsFixtures(t *testing.T) {
	checkFixtures(t, "azurepoll", azurePollSegments)
}

func azurePollSegments(fset *token.FileSet, rel string, f *ast.File) []site {
	return declSites(fset, rel, f, func(n ast.Node, _ ast.Decl) bool {
		return literalMatches(n, func(s string) bool {
			return slices.ContainsFunc([]string{
				"operationstatuses", "operationresults", "asyncoperations", "azureasyncoperation",
			}, func(seg string) bool { return strings.Contains(s, seg) })
		})
	})
}

// literalMatches reports whether n is a string literal whose lower-case value
// matches.
func literalMatches(n ast.Node, match func(string) bool) bool {
	lit, ok := n.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return false
	}

	v, err := strconv.Unquote(lit.Value)

	return err == nil && match(strings.ToLower(v))
}
