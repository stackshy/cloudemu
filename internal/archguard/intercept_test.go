package archguard

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/driverscan"
)

const (
	providersPrefix = modulePath + "/providers/"
	interceptGen    = "intercept_gen.go"
	mockName        = "Mock"
)

// factoryFiles are the provider factories whose structs hold the services.
func factoryFiles() []string {
	return []string{"providers/aws/aws.go", "providers/azure/azure.go", "providers/gcp/gcp.go", "providers/oci/oci.go"}
}

// TestGuardEveryDriverCallIsIntercepted keeps every driver call on the
// interceptor chain. In every provider package, each exported context-first
// Mock method is a method of the generated API, lifecycle plumbing, or
// marked //cloudemu:nointercept with a reason. No field of a factory's
// Provider or GlobalServices holds the Mock of a package that has an API.
// The Kubernetes engine has no generated API: its context-first methods run
// the chain themselves.
func TestGuardEveryDriverCallIsIntercepted(t *testing.T) {
	s := repo(t)

	var problems []string

	for _, dir := range mockDirs(t, s) {
		methods, err := driverscan.InterceptableMethods(filepath.Join(s.root, filepath.FromSlash(dir)))
		if err != nil {
			t.Fatal(err)
		}

		onAPI := apiMethods(t, s, dir)

		for _, m := range methods {
			if !onAPI[m.Name] {
				problems = append(problems, fmt.Sprintf("%s/%s: Mock.%s is not on the API: run go generate ./..., "+
					"or mark it //cloudemu:nointercept <reason>", dir, m.File, m.Name))
			}
		}
	}

	for _, st := range s.ruleSites(t, factoryFiles(), mockName, mockFieldSites(s.root)) {
		problems = append(problems, fmt.Sprintf("%s: %s holds the mock of a package with an API; the field is the API",
			st.pos, st.key))
	}

	problems = append(problems, engineProblems(t, s)...)

	slices.Sort(problems)

	for _, p := range problems {
		t.Error(p)
	}
}

const (
	engineDir  = "providers/kubernetes"
	engineName = "APIServer"
)

// engineProblems returns the exported context-first methods of the Kubernetes
// engine that neither run its interceptor chain nor are lifecycle plumbing or
// marked //cloudemu:nointercept.
func engineProblems(t *testing.T, s *source) []string {
	t.Helper()

	markers, err := driverscan.MethodMarkers(filepath.Join(s.root, filepath.FromSlash(engineDir)))
	if err != nil {
		t.Fatal(err)
	}

	marked := map[string]bool{}

	for _, m := range markers {
		if m.Recv == engineName && m.Kind == driverscan.MarkerNoIntercept && m.Arg != "" {
			marked[m.Method] = true
		}
	}

	var (
		out     []string
		onChain int
	)

	for rel, f := range s.filesWith(t, prodFiles(s.files, []string{engineDir + "/"}), "*"+engineName+")") {
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || !engineCall(fn) || driverscan.LifecycleMethod(fn.Name.Name) || marked[fn.Name.Name] {
				continue
			}

			if usesChain(fn.Body) {
				onChain++
				continue
			}

			out = append(out, fmt.Sprintf("%s: %s.%s does not run the interceptor chain: add it to intercept.go, "+
				"or mark it //cloudemu:nointercept <reason>", rel, engineName, fn.Name.Name))
		}
	}

	if onChain == 0 {
		out = append(out, engineDir+": no "+engineName+" method runs the interceptor chain")
	}

	return out
}

// engineCall reports an exported APIServer method whose first parameter is a
// context.Context.
func engineCall(fn *ast.FuncDecl) bool {
	if fn.Recv == nil || !fn.Name.IsExported() || recvType(fn.Recv.List[0].Type) != engineName || len(fn.Type.Params.List) == 0 {
		return false
	}

	sel, ok := fn.Type.Params.List[0].Type.(*ast.SelectorExpr)

	return ok && sel.Sel.Name == "Context"
}

// usesChain reports whether body passes the receiver's chain to a call.
func usesChain(body *ast.BlockStmt) bool {
	found := false

	ast.Inspect(body, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			found = found || slices.ContainsFunc(call.Args, func(arg ast.Expr) bool {
				sel, ok := arg.(*ast.SelectorExpr)

				return ok && sel.Sel.Name == "chain"
			})
		}

		return !found
	})

	return found
}

func TestEveryDriverCallIsInterceptedFixtures(t *testing.T) {
	checkFixtures(t, "intercept", mockFieldSites(repo(t).root))
}

// mockDirs returns the package directories of the cloud providers that
// declare a Mock. TestGuardEveryDriverCallIsIntercepted checks the Kubernetes
// engine, which has no Mock, on its own.
func mockDirs(t *testing.T, s *source) []string {
	t.Helper()

	clouds := []string{"providers/aws/", "providers/azure/", "providers/gcp/", "providers/oci/", "providers/openshift/"}
	seen := map[string]bool{}

	for rel := range s.filesWith(t, prodFiles(s.files, clouds), "type "+mockName+" struct") {
		seen[path.Dir(rel)] = true
	}

	dirs := make([]string, 0, len(seen))
	for d := range seen {
		dirs = append(dirs, d)
	}

	slices.Sort(dirs)

	return dirs
}

// apiMethods returns the methods intercept_gen.go of dir declares on API.
func apiMethods(t *testing.T, s *source, dir string) map[string]bool {
	t.Helper()

	out := map[string]bool{}

	rel := dir + "/" + interceptGen
	if !slices.Contains(s.files, rel) {
		return out
	}

	f, err := s.parse(rel)
	if err != nil {
		t.Fatal(err)
	}

	for _, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv != nil && len(fn.Recv.List) == 1 && recvType(fn.Recv.List[0].Type) == "API" {
			out[fn.Name.Name] = true
		}
	}

	return out
}

// mockFieldSites returns the fields of Provider and GlobalServices typed
// *pkg.Mock where pkg is a provider package with a generated API.
func mockFieldSites(root string) func(*token.FileSet, string, *ast.File) []site {
	return func(fset *token.FileSet, rel string, f *ast.File) []site {
		var out []site

		for _, d := range f.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok || gd.Tok != token.TYPE {
				continue
			}

			for _, spec := range gd.Specs {
				ts := spec.(*ast.TypeSpec) //nolint:forcetypeassert // a type declaration holds type specs
				st, ok := ts.Type.(*ast.StructType)

				if !ok || (ts.Name.Name != driverscan.ProviderStruct && ts.Name.Name != "GlobalServices") {
					continue
				}

				out = append(out, mockFields(root, fset, rel, f, ts.Name.Name, st)...)
			}
		}

		return out
	}
}

func mockFields(root string, fset *token.FileSet, rel string, f *ast.File, typeName string, st *ast.StructType) []site {
	var out []site

	for _, field := range st.Fields.List {
		star, ok := field.Type.(*ast.StarExpr)
		if !ok || len(field.Names) == 0 {
			continue
		}

		sel, ok := star.X.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != mockName {
			continue
		}

		pkg, ok := sel.X.(*ast.Ident)
		if !ok {
			continue
		}

		dir, ok := providerDir(f, pkg.Name)
		if !ok {
			continue
		}

		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(dir), interceptGen)); err != nil {
			continue
		}

		p := fset.Position(field.Pos())
		out = append(out, site{key: rel + ":" + typeName + "." + field.Names[0].Name, pos: p.Filename + ":" + strconv.Itoa(p.Line)})
	}

	return out
}

// providerDir returns the repo directory of the provider package f imports
// as name.
func providerDir(f *ast.File, name string) (string, bool) {
	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil || !strings.HasPrefix(p, providersPrefix) || importName(f, p) != name {
			continue
		}

		return strings.TrimPrefix(p, modulePath+"/"), true
	}

	return "", false
}

// TestGuardWiringSelectsRawMocks keeps the wiring between the services of a
// cloud below the interceptors: in the package of a provider factory
// (providers/<cloud>/*.go) an intercepted method of a service is taken from
// its .Mock, in a call and as a function value. CheckWiringUsesRawMocks walks
// what the mocks hold and cannot see into a closure or through the provider
// pointer, which discovery adapters and taggers are made of.
func TestGuardWiringSelectsRawMocks(t *testing.T) {
	s := repo(t)

	for _, factory := range factoryFiles() {
		f, err := s.parse(factory)
		if err != nil {
			t.Fatal(err)
		}

		intercepted := map[string]map[string]bool{}

		for field, dir := range driverscan.ProviderMockDirsByField(s.root, f, driverscan.ImportAliases(f)) {
			rel, err := filepath.Rel(s.root, dir)
			if err != nil || !filepath.IsAbs(dir) {
				rel = dir
			}

			if m := apiMethods(t, s, filepath.ToSlash(rel)); len(m) > 0 {
				intercepted[field] = m
			}
		}

		if len(intercepted) == 0 {
			t.Fatalf("%s: no field of the provider has an intercepted method", factory)
		}

		cloud := path.Dir(factory) + "/"

		for _, rel := range prodFiles(s.files, []string{cloud}) {
			if path.Dir(rel)+"/" != cloud {
				continue
			}

			f, err := s.parse(rel)
			if err != nil {
				t.Fatal(err)
			}

			for _, p := range wiringProblems(s.fset, f, intercepted) {
				t.Error(p)
			}
		}
	}
}

// wiringProblems returns the selections <provider>.<field>.<method> of f whose
// method runs the interceptors.
func wiringProblems(fset *token.FileSet, f *ast.File, intercepted map[string]map[string]bool) []string {
	var out []string

	ast.Inspect(f, func(n ast.Node) bool {
		method, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}

		if field, ok := method.X.(*ast.SelectorExpr); ok && intercepted[field.Sel.Name][method.Sel.Name] {
			out = append(out, fmt.Sprintf("%s: %s.%s runs the interceptors: one service calls another through its raw mock, %s.Mock.%s, "+
				"so one caller request runs the chain once", fset.Position(n.Pos()), field.Sel.Name, method.Sel.Name,
				field.Sel.Name, method.Sel.Name))
		}

		return true
	})

	return out
}

func TestWiringSelectsRawMocksCatches(t *testing.T) {
	t.Parallel()

	fset := token.NewFileSet()

	f, err := parser.ParseFile(fset, "wiring.go", `package aws

func wire(p *Provider, d discovery) {
	d.p.ECS.ListClusters(ctx)
	d.p.ECS.Mock.ListClusters(ctx)
	tag(func() error { return p.ACM.AddTagsToCertificate(ctx, arn, nil) })
	store(p.ACM.AddTagsToCertificate)
	p.ACM.SetMonitoring(nil)
}`, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}

	got := wiringProblems(fset, f, map[string]map[string]bool{"ECS": {"ListClusters": true}, "ACM": {"AddTagsToCertificate": true}})

	want := []string{"wiring.go:4:2: ECS.ListClusters", "wiring.go:6:28: ACM.AddTagsToCertificate", "wiring.go:7:8: ACM.AddTagsToCertificate"}
	if len(got) != len(want) {
		t.Fatalf("problems = %q, want %d", got, len(want))
	}

	for i := range want {
		if !strings.HasPrefix(got[i], want[i]) {
			t.Errorf("problem %d = %q, want %q", i, got[i], want[i])
		}
	}
}

// TestGuardServerWiringPassesAPI keeps the server on the providers' APIs, so
// every driver call it makes runs the interceptors. No non-test file in
// server/** or cmd/** selects .Mock from a value, except the serverkit sites
// that seed state, which must never be recorded or
// injected (allow lines). No non-test file in server/** calls a constructor
// of a provider package: a handler that builds its own store bypasses the
// provider's chain and its snapshot. Ratchet testdata/server_wiring.txt,
// keyed path:Func:.Mock or path:Func:<package>.<constructor>.
func TestGuardServerWiringPassesAPI(t *testing.T) {
	s := repo(t)

	checkRatchet(t, "server_wiring", s.ruleSites(t, prodFiles(s.files, []string{"server/", "cmd/"}), "", serverWiringSites))
}

func TestServerWiringPassesAPIFixtures(t *testing.T) {
	checkFixtures(t, "server_wiring", serverWiringSites)
}

// serverWiringSites returns a site per .Mock selection on a value, and in
// server/** per call of a New* function of a provider package.
func serverWiringSites(fset *token.FileSet, rel string, f *ast.File) []site {
	imports := map[string]string{}

	for _, imp := range f.Imports {
		if p, err := strconv.Unquote(imp.Path.Value); err == nil {
			imports[importName(f, p)] = p
		}
	}

	ctors := strings.HasPrefix(rel, "server/")

	var out []site

	for _, d := range f.Decls {
		ast.Inspect(d, func(n ast.Node) bool {
			if label := serverWiringLabel(n, imports, ctors); label != "" {
				p := fset.Position(n.Pos())
				out = append(out, site{key: declKey(rel, d) + ":" + label, pos: p.Filename + ":" + strconv.Itoa(p.Line)})
			}

			return true
		})
	}

	return out
}

// serverWiringLabel names what n breaks: ".Mock" for a selection of a raw
// mock from a value, "<package>.<constructor>" for a provider constructor
// call, or "".
func serverWiringLabel(n ast.Node, imports map[string]string, ctors bool) string {
	switch x := n.(type) {
	case *ast.SelectorExpr:
		if x.Sel.Name != mockName {
			return ""
		}

		if id, ok := x.X.(*ast.Ident); ok && imports[id.Name] != "" {
			return "" // pkg.Mock, a type
		}

		return "." + mockName
	case *ast.CallExpr:
		sel, ok := x.Fun.(*ast.SelectorExpr)
		if !ctors || !ok || !strings.HasPrefix(sel.Sel.Name, "New") {
			return ""
		}

		id, ok := sel.X.(*ast.Ident)
		if !ok || !strings.HasPrefix(imports[id.Name], providersPrefix) {
			return ""
		}

		return strings.TrimPrefix(imports[id.Name], modulePath+"/") + "." + sel.Sel.Name
	default:
		return ""
	}
}
