package archguard

import (
	"fmt"
	"go/ast"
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

	slices.Sort(problems)

	for _, p := range problems {
		t.Error(p)
	}
}

func TestEveryDriverCallIsInterceptedFixtures(t *testing.T) {
	checkFixtures(t, "intercept", mockFieldSites(repo(t).root))
}

// mockDirs returns the package directories of the cloud providers that
// declare a Mock. The Kubernetes engine joins the rule when it gets its API.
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

// TestGuardServerWiringPassesAPI keeps the server on the providers' APIs, so
// every driver call it makes runs the interceptors. No non-test file in
// server/** or cmd/** selects .Mock from a value, except the serverkit sites
// that seed state and resolve identities, which must never be recorded or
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
