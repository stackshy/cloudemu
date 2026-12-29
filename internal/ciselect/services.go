package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// Where the repository says which rows belong to a service. Nothing here is a
// list of its own: the snapshot tags of the providers name the package of each
// snapshot key, the Terraform rows name their fixture and leg, a state row starts
// with its cloud and service, and the compat page has the services with a cell.
const (
	fixtureFile = "contrib/terraform/lifecycle_test.go"
	stateRows   = harness + "/runcheck/rows/realuser-binary"
	compatFile  = "docs/compat/compat.json"
	compatDir   = "compat"
	stateTest   = "TestServeStateRoundTrip"
	// The guard that wants a state row for each snapshot key starts every row
	// of a leg, so a run of some rows leaves it out.
	stateGuard    = "TestGuardStateRowsCoverSnapshotKeys"
	lifecycleTest = "TestTerraformLifecycle"
)

var errServices = errors.New("the rows of the services cannot be read")

// fixture is a row of TestTerraformLifecycle.
type fixture struct {
	name, of, leg string
	// both says the row also runs without serve, in the process of the test.
	both bool
}

// dir is the directory of the fixture below contrib/terraform/fixtures.
func (x *fixture) dir() string { return cmp.Or(x.of, x.name) }

// services is what the repository says about its services, each named
// <cloud>/<directory below providers/<cloud>>.
type services struct {
	known    map[string]bool
	keys     map[string]string // <cloud>/<snapshot key> to the service
	fixtures []fixture
	states   map[string]string // the <cloud>/<name> of a state row to the service, "" when unknown
	compat   map[string]bool   // the portable services with a compat cell
	contrib  map[string]bool   // the packages whose symbols a contrib module can name
}

// readServices reads the checkout at root, whose packages g holds.
func readServices(root string, g *graph) (*services, error) {
	s := &services{known: map[string]bool{}, contrib: map[string]bool{}, compat: map[string]bool{},
		keys: map[string]string{}, states: map[string]string{}}

	for dir := range g.packages {
		if of := serviceOf(dir); of != "" && strings.HasPrefix(dir, "providers/") {
			s.known[of] = true
		}
	}

	for _, c := range []string{aws, azure, gcp, oci} {
		if err := s.readKeys(root, c); err != nil {
			return nil, err
		}
	}

	if err := errors.Join(s.readFixtures(root), s.readStates(root), s.readCompat(root), s.readContrib(root)); err != nil {
		return nil, err
	}

	if min(len(s.known), len(s.keys), len(s.fixtures), len(s.states), len(s.compat), len(s.contrib)) == 0 {
		return nil, fmt.Errorf("%w: a source names none", errServices)
	}

	return s, nil
}

// serviceOf is the service of a package directory of a provider or a server,
// "" for any other directory.
func serviceOf(dir string) string {
	layer, rest, _ := strings.Cut(dir, "/")
	cloud, name, ok := strings.Cut(rest, "/")

	if !ok || layer != "providers" && layer != serverDir || !slices.Contains([]string{aws, azure, gcp, oci}, cloud) {
		return ""
	}

	name, _, _ = strings.Cut(name, "/")

	return cloud + "/" + name
}

func parse(root, file string) (*ast.File, error) {
	return parser.ParseFile(token.NewFileSet(), filepath.Join(root, filepath.FromSlash(file)), nil, parser.SkipObjectResolution)
}

// readKeys reads the snapshot tags of a provider: S3 *s3.API `snapshot:"s3"`.
func (s *services) readKeys(root, cloud string) error {
	f, err := parse(root, "providers/"+cloud+"/"+cloud+".go")
	if err != nil {
		return err
	}

	imports := importDirs(f)

	ast.Inspect(f, func(n ast.Node) bool {
		field, ok := n.(*ast.Field)
		if !ok || field.Tag == nil {
			return true
		}

		_, key, _ := strings.Cut(field.Tag.Value, `snapshot:"`)
		key, _, _ = strings.Cut(key, `"`)

		if of := serviceOf(imports[packageOf(field.Type)]); key != "" && of != "" {
			s.keys[cloud+"/"+key] = of
		}

		return true
	})

	return nil
}

// importDirs maps the name of an import to its directory in this repository.
func importDirs(f *ast.File) map[string]string {
	out := map[string]string{}

	for _, i := range f.Imports {
		p, _ := strconv.Unquote(i.Path.Value)

		name := path.Base(p)
		if i.Name != nil {
			name = i.Name.Name
		}

		if _, dir, ok := strings.Cut(p, "/v2/"); ok {
			out[name] = dir
		}
	}

	return out
}

// packageOf is s3 for the type *s3.API, "" for any other form.
func packageOf(e ast.Expr) string {
	star, ok := e.(*ast.StarExpr)
	if !ok {
		return ""
	}

	sel, ok := star.X.(*ast.SelectorExpr)
	if !ok {
		return ""
	}

	x, ok := sel.X.(*ast.Ident)
	if !ok {
		return ""
	}

	return x.Name
}

// service names a snapshot key or a directory, "" when neither is known.
func (s *services) service(name string) string {
	if of := s.keys[name]; of != "" {
		return of
	}

	if s.known[name] {
		return name
	}

	return ""
}

// readContrib finds the packages the code of the contrib modules imports, and those
// it reaches without an import, through a field of a provider, such as
// cloud.ElastiCache.ReconcileEngines.
func (s *services) readContrib(root string) error {
	names := map[string]bool{}

	err := filepath.WalkDir(filepath.Join(root, "contrib"), func(file string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(file, ".go") {
			return err
		}

		f, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}

		for _, dir := range importDirs(f) {
			s.contrib[dir] = true
		}

		ast.Inspect(f, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok {
				names[sel.Sel.Name] = true
			}

			return true
		})

		return nil
	})

	for _, c := range []string{aws, azure, gcp, oci} {
		err = errors.Join(err, s.readFields(root, c, names))
	}

	return err
}

// readFields adds the packages of the fields of a provider that have one of the
// names.
func (s *services) readFields(root, c string, names map[string]bool) error {
	f, err := parse(root, "providers/"+c+"/"+c+".go")
	if err != nil {
		return err
	}

	imports := importDirs(f)

	ast.Inspect(f, func(n ast.Node) bool {
		field, ok := n.(*ast.Field)
		if !ok {
			return true
		}

		named := slices.ContainsFunc(field.Names, func(i *ast.Ident) bool { return names[i.Name] })
		if dir := imports[packageOf(field.Type)]; dir != "" && named {
			s.contrib[dir] = true
		}

		return true
	})

	return nil
}

// readFixtures reads the rows of TestTerraformLifecycle.
func (s *services) readFixtures(root string) error {
	f, err := parse(root, fixtureFile)
	if err != nil {
		return err
	}

	legs := map[string]string{}

	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.ValueSpec:
			addLegs(legs, n)
		case *ast.FuncDecl:
			if n.Name.Name != "lifecycleRows" {
				return true
			}

			s.fixtures = fixtureRows(n, legs)

			return false
		}

		return true
	})

	for _, x := range s.fixtures {
		if x.name == "" || x.leg == "" {
			return fmt.Errorf("%w: %s has a row without a plain name or leg: %+v", errServices, fixtureFile, x)
		}
	}

	return nil
}

// addLegs reads the constants legAWSServe = "aws-serve".
func addLegs(legs map[string]string, n *ast.ValueSpec) {
	for i, v := range n.Values {
		if lit, ok := v.(*ast.BasicLit); ok && i < len(n.Names) && strings.HasPrefix(n.Names[i].Name, "leg") {
			legs[n.Names[i].Name], _ = strconv.Unquote(lit.Value)
		}
	}
}

func fixtureRows(fn *ast.FuncDecl, legs map[string]string) []fixture {
	var out []fixture

	ast.Inspect(fn, func(n ast.Node) bool {
		lit, ok := n.(*ast.CompositeLit)
		if !ok || lit.Type != nil || len(lit.Elts) == 0 {
			return true
		}

		x, ok := fixtureRow(lit, legs)
		if ok {
			out = append(out, x)
		}

		return !ok
	})

	return out
}

// fixtureRow reads one row, false when its elements are no fields.
func fixtureRow(lit *ast.CompositeLit, legs map[string]string) (x fixture, ok bool) {
	for _, e := range lit.Elts {
		kv, ok := e.(*ast.KeyValueExpr)
		if !ok {
			return fixture{}, false
		}

		switch fmt.Sprint(kv.Key) {
		case "Name":
			x.name = strings.Join(literals(kv.Value), "")
		case "Fixture":
			x.of = strings.Join(literals(kv.Value), "")
		case "Leg":
			x.leg = legs[fmt.Sprint(kv.Value)]
		case "Backends":
			x.both = fmt.Sprint(kv.Value) == "both"
		}
	}

	return x, true
}

// literals returns the strings in an expression.
func literals(e ast.Expr) []string {
	var out []string

	ast.Inspect(e, func(n ast.Node) bool {
		if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
			v, _ := strconv.Unquote(lit.Value)
			out = append(out, v)
		}

		return true
	})

	return out
}

// readStates reads the state rows of every leg: <test>/<mode>/<cloud>/<name>/<row>.
func (s *services) readStates(root string) error {
	for _, leg := range servetest.Legs() {
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(stateRows), string(leg)+".txt"))
		if err != nil {
			return err
		}

		for row := range strings.Lines(string(b)) {
			_, test, _ := strings.Cut(strings.TrimSpace(row), ":")
			if e := strings.Split(test, "/"); len(e) > 3 && e[0] == stateTest {
				s.states[e[2]+"/"+e[3]] = s.service(e[2] + "/" + e[3])
			}
		}
	}

	return nil
}

func (s *services) readCompat(root string) error {
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(compatFile)))
	if err != nil {
		return err
	}

	var cells []struct {
		Service   string `json:"service"`
		Providers map[string]struct {
			Clients map[string]string `json:"clients"`
		} `json:"providers"`
	}

	if err := json.Unmarshal(b, &cells); err != nil {
		return err
	}

	for _, c := range cells {
		for _, p := range c.Providers {
			if len(p.Clients) > 0 {
				s.compat[c.Service] = true
			}
		}
	}

	return nil
}
