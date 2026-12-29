package archguard

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// driverMethod matches a line of driver_api.golden that is a method of a
// driver interface: package directory, interface and method.
var driverMethod = regexp.MustCompile(`^(services/[^\s(]+/driver)\.(\w+)\.(\w+)\(`)

// TestGuardDriverOpsServed keeps the wire server level with the Go library:
// every method of a driver interface is used by a package under server/ that
// imports that driver. A method without one is reachable only from Go code.
// testdata/driver_ops_unserved.txt says why each of today's may be: allow for
// one that is no caller operation of the cloud or that the server reaches
// under another name, drift for an operation serve still lacks.
func TestGuardDriverOpsServed(t *testing.T) {
	s := repo(t)

	golden, err := s.read(path.Join(archguardData, driverAPIGolden))
	if err != nil {
		t.Fatal(err)
	}

	files := map[string]*ast.File{}

	for _, rel := range prodFiles(s.files, []string{"server/"}) {
		if files[rel], err = s.parse(rel); err != nil {
			t.Fatal(err)
		}
	}

	checkRatchetClasses(t, "driver_ops_unserved", unservedOps(splitLines(string(golden)), files), classAllow, classDrift)
}

// unservedOps returns a site for each driver method of golden that no package
// of files both imports the driver of and selects by name.
func unservedOps(golden []string, files map[string]*ast.File) []site {
	imports := map[string]map[string]bool{}  // driver package -> server packages that import it
	selected := map[string]map[string]bool{} // server package -> names it selects

	for rel, f := range files {
		dir := path.Dir(rel)
		if selected[dir] == nil {
			selected[dir] = map[string]bool{}
		}

		for _, imp := range f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			p = strings.TrimPrefix(p, modulePath+"/")

			if imports[p] == nil {
				imports[p] = map[string]bool{}
			}

			imports[p][dir] = true
		}

		ast.Inspect(f, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok {
				selected[dir][sel.Sel.Name] = true
			}

			return true
		})
	}

	var out []site

	for i, l := range golden {
		m := driverMethod.FindStringSubmatch(l)
		if m == nil {
			continue
		}

		served := false
		for dir := range imports[m[1]] {
			served = served || selected[dir][m[3]]
		}

		if !served {
			out = append(out, site{key: m[1] + "." + m[2] + "." + m[3], pos: fmt.Sprintf("%s/%s:%d", archguardData, driverAPIGolden, i+1)})
		}
	}

	return out
}

func TestDriverOpsServedCatches(t *testing.T) {
	t.Parallel()

	golden := []string{
		"services/x/driver.X.Create(context.Context) error",
		"services/x/driver.X.Forgotten(context.Context) error",
		"services/y/driver.Y.Delete(context.Context) error",
		"services/x/driver.Config.Name string",
	}
	files := map[string]*ast.File{
		"server/aws/x/handler.go": parseSource(t, `package x
import "github.com/stackshy/cloudemu/v2/services/x/driver"
type h struct{ d driver.X }`),
		"server/aws/x/create.go": parseSource(t, "package x\nfunc (h h) create() { h.d.Create(nil) }"),
		// It selects Delete and does not import the driver of y.
		"server/aws/z/z.go": parseSource(t, "package z\nfunc f(v v) { v.Delete() }"),
	}

	var got []string
	for _, s := range unservedOps(golden, files) {
		got = append(got, s.key)
	}

	if want := []string{"services/x/driver.X.Forgotten", "services/y/driver.Y.Delete"}; !slices.Equal(got, want) {
		t.Fatalf("unserved = %v, want %v", got, want)
	}
}

func parseSource(t *testing.T, src string) *ast.File {
	t.Helper()

	f, err := parser.ParseFile(token.NewFileSet(), "x.go", src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}

	return f
}

// libraryOnlyOptions are the options of config that serve does not set, each
// with the reason.
func libraryOnlyOptions() map[string]string {
	return map[string]string{
		"WithClock":         "a fake clock is for Go tests; serve runs on the real one, moved by the time travel endpoint",
		"WithLatency":       "serve waits --latency once per request in the listener, so the providers must not wait again",
		"WithCompartmentID": "serve has no flag for it yet: the OCI compartment is the tenancy of --tenancy-ocid",
		"WithRealm":         "serve has no flag for it yet: OCIDs use the commercial realm",
	}
}

// serveOptionDirs are the packages that turn serve flags into options.
func serveOptionDirs() []string {
	return []string{"server/serverkit", "server/serveflags", "cmd/cloudemu", "contrib/server"}
}

// TestGuardServeReachesEveryOption keeps serve level with the Go library: every
// config.With option is set by the code behind serve and its flags, or is in
// libraryOnlyOptions with the reason.
func TestGuardServeReachesEveryOption(t *testing.T) {
	s := repo(t)

	options, serve := map[string]*ast.File{}, map[string]*ast.File{}

	for _, rel := range prodFiles(s.files, []string{"config/"}) {
		f, err := s.parse(rel)
		if err != nil {
			t.Fatal(err)
		}

		options[rel] = f
	}

	// contrib/server is a module of its own, which repo does not scan.
	for _, dir := range serveOptionDirs() {
		names, err := filepath.Glob(filepath.Join(s.root, filepath.FromSlash(dir), "*.go"))
		if err != nil {
			t.Fatal(err)
		}

		for _, name := range names {
			if strings.HasSuffix(name, "_test.go") {
				continue
			}

			src, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}

			serve[dir+"/"+filepath.Base(name)] = parseSource(t, string(src))
		}
	}

	for _, p := range optionProblems(options, serve, libraryOnlyOptions()) {
		t.Error(p)
	}
}

// optionProblems reports each option constructor of the options files that no
// serve file names and libraryOnly does not list, and each stale entry.
func optionProblems(options, serve map[string]*ast.File, libraryOnly map[string]string) []string {
	named := map[string]bool{}

	for _, f := range serve {
		ast.Inspect(f, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok {
				if x, ok := sel.X.(*ast.Ident); ok && x.Name == "config" {
					named[sel.Sel.Name] = true
				}
			}

			return true
		})
	}

	var out []string

	known := map[string]bool{}

	for _, rel := range slices.Sorted(maps.Keys(options)) {
		for _, d := range options[rel].Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || !returnsOption(fn) {
				continue
			}

			name := fn.Name.Name
			known[name] = true

			switch reason, listed := libraryOnly[name]; {
			case listed && named[name]:
				out = append(out, fmt.Sprintf("%s: serve sets config.%s now: remove it from libraryOnlyOptions", rel, name))
			case listed && reason == "":
				out = append(out, fmt.Sprintf("%s: config.%s needs a reason in libraryOnlyOptions", rel, name))
			case !listed && !named[name]:
				out = append(out, fmt.Sprintf("%s: no code behind serve sets config.%s, so it works only from Go. Give it a flag in "+
					"server/serveflags, or add it to libraryOnlyOptions with the reason", rel, name))
			}
		}
	}

	for _, name := range slices.Sorted(maps.Keys(libraryOnly)) {
		if !known[name] {
			out = append(out, fmt.Sprintf("libraryOnlyOptions lists config.%s, which does not exist", name))
		}
	}

	return out
}

// returnsOption reports whether fn is an exported With function whose only
// result is an Option.
func returnsOption(fn *ast.FuncDecl) bool {
	if !strings.HasPrefix(fn.Name.Name, "With") || fn.Type.Results == nil || len(fn.Type.Results.List) != 1 {
		return false
	}

	id, ok := fn.Type.Results.List[0].Type.(*ast.Ident)

	return ok && id.Name == "Option"
}

func TestServeReachesEveryOptionCatches(t *testing.T) {
	t.Parallel()

	options := map[string]*ast.File{"config/options.go": parseSource(t, `package config
func WithRegion(r string) Option { return nil }
func WithStrictNames() Option { return nil }
func WithClock() Option { return nil }
func WithNothing() int { return 0 }`)}
	serve := map[string]*ast.File{"server/serveflags/serveflags.go": parseSource(t, `package serveflags
func opts() { _ = config.WithRegion("r"); _ = other.WithStrictNames() }`)}

	for name, tc := range map[string]struct {
		libraryOnly map[string]string
		want        []string
	}{
		"new option":   {map[string]string{"WithClock": "tests"}, []string{"sets config.WithStrictNames"}},
		"stale reason": {map[string]string{"WithClock": "tests", "WithStrictNames": "x", "WithRegion": "x"}, []string{"config.WithRegion now"}},
		"no reason":    {map[string]string{"WithClock": "", "WithStrictNames": "x"}, []string{"config.WithClock needs a reason"}},
		"gone option":  {map[string]string{"WithClock": "x", "WithStrictNames": "x", "WithOld": "x"}, []string{"config.WithOld, which does not exist"}},
	} {
		t.Run(name, func(t *testing.T) {
			got := optionProblems(options, serve, tc.libraryOnly)
			if len(got) != len(tc.want) {
				t.Fatalf("problems = %q, want %q", got, tc.want)
			}

			for i := range got {
				if !strings.Contains(got[i], tc.want[i]) {
					t.Errorf("problem = %q, want %q", got[i], tc.want[i])
				}
			}
		})
	}
}

// cloudSDKs are the import path prefixes of each cloud's Go SDKs.
func cloudSDKs() map[string][]string {
	gcp := []string{"cloud.google.com/go/", "google.golang.org/api/", "github.com/google/go-containerregistry/", "firebase.google.com/go/"}

	return map[string][]string{
		"aws":       {"github.com/aws/aws-sdk-go-v2/service/", "github.com/google/go-containerregistry/", "github.com/opensearch-project/"},
		"azure":     {"github.com/Azure/", "github.com/databricks/databricks-sdk-go", "github.com/microsoftgraph/", "github.com/eclipse/paho"},
		"gcp":       gcp,
		"grpc":      gcp, // server/grpc serves Google Cloud only
		"oci":       {"github.com/oracle/oci-go-sdk/"},
		"openshift": {"github.com/openshift-online/ocm-sdk-go", "github.com/openshift-online/ocm-api-model"},
	}
}

// sdkNames are the SDK package names that differ from the handler's.
func sdkNames() map[string]string {
	return map[string]string{"oci/notifications": "ons"}
}

// TestGuardHandlersHaveSDKTest wants a test with the cloud's own SDK for each
// handler package server/<cloud>/<svc>: a test file of the package, or one of
// server/<cloud> or cmd/cloudemu that imports an SDK package named after the
// service. testdata/handler_sdk_test.txt lists the handlers without one: allow
// when no SDK calls the handler by itself, drift when the test is missing.
func TestGuardHandlersHaveSDKTest(t *testing.T) {
	s := repo(t)

	handlers := map[string]bool{}

	for rel, f := range s.filesWith(t, prodFiles(s.files, serverCloudScope()), "ServeHTTP") {
		dir := path.Dir(rel)
		if strings.Count(dir, "/") == 2 && declaresServeHTTP(f) {
			handlers[dir] = true
		}
	}

	tests := map[string][]string{}

	for _, rel := range s.files {
		if !strings.HasSuffix(rel, "_test.go") || !hasAnyPrefix(rel, []string{"server/", "cmd/cloudemu/"}) {
			continue
		}

		f, err := s.parse(rel)
		if err != nil {
			t.Fatal(err)
		}

		for _, imp := range f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			tests[path.Dir(rel)] = append(tests[path.Dir(rel)], p)
		}
	}

	checkRatchetClasses(t, "handler_sdk_test", handlersWithoutSDK(slices.Sorted(maps.Keys(handlers)), tests), classAllow, classDrift)
}

// declaresServeHTTP reports whether f has a ServeHTTP method.
func declaresServeHTTP(f *ast.File) bool {
	return slices.ContainsFunc(f.Decls, func(d ast.Decl) bool {
		fn, ok := d.(*ast.FuncDecl)

		return ok && fn.Recv != nil && fn.Name.Name == "ServeHTTP"
	})
}

// handlersWithoutSDK returns the handler directories no SDK test covers. tests
// holds the imports of the test files per directory.
func handlersWithoutSDK(handlers []string, tests map[string][]string) []site {
	var out []site

	for _, dir := range handlers {
		cloud, svc := path.Base(path.Dir(dir)), path.Base(dir)

		isSDK := func(p string) bool { return hasAnyPrefix(p, cloudSDKs()[cloud]) }
		named := func(p string) bool {
			if alias := sdkNames()[cloud+"/"+svc]; alias != "" {
				return isSDK(p) && path.Base(p) == alias
			}

			return isSDK(p) && strings.Contains(p, svc)
		}

		if slices.ContainsFunc(tests[dir], isSDK) || slices.ContainsFunc(tests[path.Dir(dir)], named) ||
			slices.ContainsFunc(tests["cmd/cloudemu"], named) {
			continue
		}

		out = append(out, site{key: dir, pos: dir})
	}

	return out
}

func TestHandlersHaveSDKTestCatches(t *testing.T) {
	t.Parallel()

	const batch = "github.com/aws/aws-sdk-go-v2/service/batch"

	handlers := []string{"server/aws/batch", "server/azure/batch", "server/azure/iothub", "server/oci/notifications", "server/oci/vcn", "server/oci/vault"}
	got := handlersWithoutSDK(handlers, map[string][]string{
		"server/aws/batch":    {"testing", batch},
		"server/azure/iothub": {"testing", "net/http"},
		"server/oci":          {"github.com/oracle/oci-go-sdk/v65/vault"},
		"cmd/cloudemu":        {batch, "github.com/oracle/oci-go-sdk/v65/ons"},
	})

	keys := make([]string, len(got))
	for i, s := range got {
		keys[i] = s.key
	}

	if want := []string{"server/azure/batch", "server/azure/iothub", "server/oci/vcn"}; !slices.Equal(keys, want) {
		t.Fatalf("handlers without an SDK test = %v, want %v", keys, want)
	}
}
