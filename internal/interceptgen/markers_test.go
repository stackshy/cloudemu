package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/driverscan"
)

// TestMarkersGolden generates a marked method for every recording helper and
// compares it with the committed file.
func TestMarkersGolden(t *testing.T) {
	dir := fixture(t, "markers/golden")

	got, err := generate(target{dir: dir, service: "golden"})
	if err != nil {
		t.Fatalf("generate: %v", err)
	}

	path := filepath.Join(dir, genFile)
	if *update {
		if err := os.WriteFile(path, got, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(got, want) {
		t.Fatalf("testdata/markers/golden/%s is stale; run go test ./internal/interceptgen -run TestMarkersGolden -update\n%s",
			genFile, got)
	}
}

// TestMarkersGoldenShape checks what the golden must hold, so a wrong golden
// cannot be accepted by -update alone.
func TestMarkersGoldenShape(t *testing.T) {
	src, err := os.ReadFile(filepath.Join(fixture(t, "markers/golden"), genFile))
	if err != nil {
		t.Fatal(err)
	}

	text := string(src)

	for _, want := range []string{
		`opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"`,
		// With no chain the marked method is the mock's own.
		"if a.chain == nil {\n\t\treturn a.Mock.Create(ctx, cfg)\n\t}\n\n\treturn intercept.Call1Op(ctx, a.chain",
		`Operation: "Create", CanFail: true, OpKind: "lro"}`,
		"func(ctx context.Context, out *Item) (opdriver.Start, bool) {\n\t\t\treturn a.Mock.createOperation(ctx, cfg, out)\n\t\t})",
		"return intercept.CallEOp(ctx, a.chain",
		`Operation: "Delete", CanFail: true, OpKind: "compute"}`,
		"func(ctx context.Context) error { return a.Mock.Delete(ctx, id, force...) }",
		"func(ctx context.Context) (opdriver.Start, bool) { return a.Mock.deleteOperation(ctx, id, force) })",
		"\tintercept.Call0Op(ctx, a.chain",
		`Operation: "Push", OpKind: "arm"}`,
		"return intercept.Call1NOp(ctx, a.chain",
		"return intercept.Call2Op(ctx, a.chain",
		"func(ctx context.Context, out1 *Item, out2 *Item) (opdriver.Start, bool) {",
		"return a.Mock.swapOperation(ctx, out, out1, out2)",
		"return a.Mock.updateOperation(ctx, id) })",
		"return intercept.Call1(ctx, a.chain",
		`Operation: "Get", CanFail: true}`,
		// A method with a name marker calls itself and is recorded as the other.
		`Native: a.native, Operation: "Get", CanFail: true},
		func() map[string]any { return map[string]any{"id": id, "filter": filter} },
		func(ctx context.Context) (*Item, error) { return a.Mock.GetFiltered(ctx, id, filter) })`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("golden lacks %q", want)
		}
	}
}

// TestMarkersGoldenCompiles vets the golden package with its generated file.
func TestMarkersGoldenCompiles(t *testing.T) {
	if out, err := exec.Command("go", "vet", "./testdata/markers/golden").CombinedOutput(); err != nil {
		t.Fatalf("go vet ./testdata/markers/golden: %v\n%s", err, out)
	}
}

// TestMarkersRejected lists the //cloudemu:operation and //cloudemu:name markers
// generation refuses.
func TestMarkersRejected(t *testing.T) {
	for _, tc := range []struct {
		fixture string
		want    error
		detail  string
	}{
		{"badkind", errOpKind, "mock.go:15: Mock.Create"},
		{"nodescribe", errNoDescribe, "Mock.createOperation"},
		{"badsignature", errNoDescribe, "createOperation(context.Context, string, int) (opdriver.Start, bool)"},
		{"pathp", errPathP, "Mock.Create"},
		{"unwrapped", errOpUnused, "Mock.Create"},
		{"nameunwrapped", errNameUnused, "Mock.GetFiltered"},
		{"nameown", errNameOwn, "mock.go:14: Mock.GetFiltered"},
		{"namegone", errNameGone, `not "Fetch"`},
		{"namechain", errNameGone, `Mock.GetSorted: //cloudemu:name needs the name of another operation of the package, not "GetFiltered"`},
		{"badarity", errOpArity, "Mock.Create (int, int, int, error)"},
	} {
		t.Run(tc.fixture, func(t *testing.T) {
			src, err := generate(target{dir: fixture(t, "markers/"+tc.fixture), service: tc.fixture})
			if !errors.Is(err, tc.want) || src != nil {
				t.Fatalf("generate = %q, %v, want %v and no source", src, err, tc.want)
			}

			if !strings.Contains(err.Error(), tc.detail) {
				t.Errorf("error %q does not name %q", err, tc.detail)
			}
		})
	}
}

// TestMarkersDescribeSignature: the describe method takes the context, the
// marked method's parameters and its results but the error, whatever its file
// calls the packages, and returns (opdriver.Start, bool).
func TestMarkersDescribeSignature(t *testing.T) {
	const (
		driverPkg = "example.com/widget/driver"
		start     = "opdriver.Start"
	)

	imports := newImportSet(nil)
	imports.add(opdriverPath, "opdriver")
	imports.add(driverPkg, "driver")

	names := map[string]string{"opdriver": opdriverPath, "driver": driverPkg, "w": driverPkg}

	for _, tc := range []struct {
		name    string
		params  []string
		results []string
		noCtx   bool
		want    bool
	}{
		{name: "match", params: []string{"[]string", "*driver.Widget"}, results: []string{start, "bool"}, want: true},
		{name: "other import name", params: []string{"[]string", "*w.Widget"}, results: []string{start, "bool"}, want: true},
		{name: "no context", params: []string{"[]string", "*driver.Widget"}, results: []string{start, "bool"}, noCtx: true},
		{name: "no result", params: []string{"[]string"}, results: []string{start, "bool"}},
		{name: "result by value", params: []string{"[]string", "driver.Widget"}, results: []string{start, "bool"}},
		{name: "variadic", params: []string{"[]string", "...*driver.Widget"}, results: []string{start, "bool"}},
		{name: "pointer start", params: []string{"[]string", "*driver.Widget"}, results: []string{"*" + start, "bool"}},
		{name: "no bool", params: []string{"[]string", "*driver.Widget"}, results: []string{start}},
		{name: "error", params: []string{"[]string", "*driver.Widget"}, results: []string{start, "error"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := driverscan.Method{
				CtxFirst: !tc.noCtx, Params: []driverscan.Param{{Type: "context.Context"}}, Results: tc.results, Imports: names,
			}
			for _, p := range tc.params {
				d.Params = append(d.Params, driverscan.Param{Type: p})
			}

			got, err := describes(&d, []string{"[]string", "*driver.Widget"}, start, imports)
			if err != nil || got != tc.want {
				t.Errorf("describes = %v, %v, want %v", got, err, tc.want)
			}
		})
	}

	unknown := driverscan.Method{
		CtxFirst: true, Params: []driverscan.Param{{Type: "context.Context"}, {Type: "gone.T"}},
		Results: []string{start, "bool"}, Imports: names,
	}
	if _, err := describes(&unknown, []string{"string"}, start, imports); !errors.Is(err, errUnknownPackage) {
		t.Errorf("describes with an unknown package = %v, want %v", err, errUnknownPackage)
	}
}
