package gcp_test

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// notOnLocationPath lists the services whose operations the shared location
// path never has to render, with the reason.
func notOnLocationPath() map[string]string {
	return map[string]string{
		"accesscontextmanager": "operations/{op}",
		"bigtable":             "operations/{op}",
		"cloudasset":           "{scope}/operations/{op}",
		"clouddns":             "managedZones/{zone}/operations/{op}",
		"cloudresourcemanager": "operations/{op}",
		"container":            "its records hold neither a result nor a detail",
		"dataproc":             "projects/{p}/regions/{r}/operations/{op}",
		"firestore":            "databases/{db}/operations/{op}",
		"servicenetworking":    "operations/{op}",
		"serviceusage":         "operations/{op}",
		"spanner":              "instances/{i}/operations/{op}",
		"sqladmin":             "projects/{p}/operations/{op}",
	}
}

// TestGuardLocationOperationRenderers: the shared location-operations handler
// answers 500 for a record with a result or a detail whose service has no
// renderer. So
// every service a GCP provider records operations for has one, or is listed in
// notOnLocationPath.
func TestGuardLocationOperationRenderers(t *testing.T) {
	services := recordedServices(t)
	if len(services) < 30 || !slices.Contains(services, "vertexai") {
		t.Fatalf("the scan found only %v", services)
	}

	cloud := cloudemu.NewGCP(config.WithGCPProjects("p"))
	ts := httptest.NewServer(gcpserver.New(gcpserver.DriversFrom(cloud)))
	t.Cleanup(ts.Close)

	exempt := notOnLocationPath()

	for _, svc := range services {
		const parent = "projects/p/locations/us-central1"

		name := parent + "/operations/" + svc

		if _, err := cloud.Operations.Record(opdriver.Start{
			Name: name, Kind: opdriver.KindLRO, Service: svc, Parent: parent, Type: "create",
			Target: parent + "/things/t", Detail: json.RawMessage(`{}`),
		}); err != nil {
			t.Fatalf("Record %s: %v", svc, err)
		}

		_, body := do(t, ts, http.MethodGet, "/v1/"+name, "")
		missing := strings.Contains(body, "has no result renderer")

		switch _, listed := exempt[svc]; {
		case missing && !listed:
			t.Errorf("service %q records operations and has no renderer: add its OperationRenderer to the renderers of "+
				"server/gcp/gcp.go, or list it in notOnLocationPath when its operations live elsewhere", svc)
		case !missing && listed:
			t.Errorf("service %q has a renderer: delete its line in notOnLocationPath", svc)
		}

		delete(exempt, svc)
	}

	for svc := range exempt {
		t.Errorf("no provider records operations for %q: delete its line in notOnLocationPath", svc)
	}
}

// recordedServices returns the Service of every operations.LocationStart call
// and opdriver.Start literal under providers/gcp.
func recordedServices(t *testing.T) []string {
	t.Helper()

	root, err := servetest.RepoRoot()
	if err != nil {
		t.Fatal(err)
	}

	found := map[string]bool{}

	if err := filepath.WalkDir(filepath.Join(root, "providers", "gcp"), func(file string, d fs.DirEntry, err error) error {
		if err != nil || !strings.HasSuffix(file, ".go") || strings.HasSuffix(file, "_test.go") {
			return err
		}

		f, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}

		ast.Inspect(f, func(n ast.Node) bool {
			if e := serviceExpr(n); e != nil {
				found[constValue(t, root, filepath.Dir(file), f, e)] = true
			}

			return true
		})

		return nil
	}); err != nil {
		t.Fatal(err)
	}

	return slices.Sorted(maps.Keys(found))
}

// serviceExpr returns the Service expression of a LocationStart call or a Start
// literal, nil for any other node.
func serviceExpr(n ast.Node) ast.Expr {
	const serviceArg = 1

	switch x := n.(type) {
	case *ast.CallExpr:
		if s, ok := x.Fun.(*ast.SelectorExpr); ok && s.Sel.Name == "LocationStart" {
			return x.Args[serviceArg]
		}
	case *ast.CompositeLit:
		if s, ok := x.Type.(*ast.SelectorExpr); !ok || s.Sel.Name != "Start" {
			return nil
		}

		for _, el := range x.Elts {
			if kv, ok := el.(*ast.KeyValueExpr); ok {
				if k, ok := kv.Key.(*ast.Ident); ok && k.Name == "Service" {
					return kv.Value
				}
			}
		}
	}

	return nil
}

// constValue resolves e, a string constant of the package in dir or of one that
// f imports.
func constValue(t *testing.T, root, dir string, f *ast.File, e ast.Expr) string {
	t.Helper()

	name := ""

	switch x := e.(type) {
	case *ast.Ident:
		name = x.Name
	case *ast.SelectorExpr:
		name = x.Sel.Name
		pkg := x.X.(*ast.Ident).Name

		for _, imp := range f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if imp.Name != nil && imp.Name.Name == pkg || imp.Name == nil && filepath.Base(p) == pkg {
				dir = filepath.Join(root, strings.TrimPrefix(p, "github.com/stackshy/cloudemu/v2/"))
			}
		}
	}

	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}

	for _, file := range files {
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}

		if v, ok := stringConst(parsed, name); ok {
			return v
		}
	}

	t.Fatalf("no string constant %q in %s", name, dir)

	return ""
}

func stringConst(f *ast.File, name string) (string, bool) {
	for _, d := range f.Decls {
		gen, ok := d.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}

		for _, spec := range gen.Specs {
			vs := spec.(*ast.ValueSpec)

			for i, n := range vs.Names {
				if n.Name != name || i >= len(vs.Values) {
					continue
				}

				if lit, ok := vs.Values[i].(*ast.BasicLit); ok {
					v, err := strconv.Unquote(lit.Value)

					return v, err == nil
				}
			}
		}
	}

	return "", false
}
