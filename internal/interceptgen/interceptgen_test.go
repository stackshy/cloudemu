package main

import (
	"bytes"
	"errors"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/driverscan"
)

var update = flag.Bool("update", false, "rewrite the golden intercept_gen.go files under testdata")

func fixture(t *testing.T, name string) string {
	t.Helper()

	dir, err := filepath.Abs(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}

	return dir
}

// TestInterceptgenGolden generates the arity fixture and compares it with
// its committed intercept_gen.go: every result list, variadics, unnamed,
// blank and clashing parameters, import names clashing with package names,
// excluded and //cloudemu:nointercept methods.
func TestInterceptgenGolden(t *testing.T) {
	dir := fixture(t, "arity")

	got, err := generate(target{dir: dir, service: "arity"})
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
		t.Fatalf("testdata/arity/%s is stale; run go test ./internal/interceptgen -run TestInterceptgenGolden -update\n%s",
			genFile, got)
	}
}

// TestInterceptgenGoldenShape checks what the golden must hold, so a wrong
// golden cannot be accepted by -update alone.
func TestInterceptgenGoldenShape(t *testing.T) {
	src, err := os.ReadFile(filepath.Join(fixture(t, "arity"), genFile))
	if err != nil {
		t.Fatal(err)
	}

	text := string(src)

	for _, want := range []string{
		header,
		"func NewAPI(m *Mock, chain *intercept.Chain, native string) *API",
		`config2 "github.com/stackshy/cloudemu/v2/config"`,
		`driver2 "github.com/stackshy/cloudemu/v2/services/database/driver"`,
		"intercept.Call0(ctx, a.chain",
		"return intercept.CallE(ctx, a.chain",
		"return intercept.Call1N(ctx, a.chain",
		"return intercept.Call1(ctx, a.chain",
		"return intercept.Call2N(ctx, a.chain",
		"return intercept.Call2(ctx, a.chain",
		"return intercept.Call3(ctx, a.chain",
		`Operation: "Value"}`,
		`Operation: "Err", CanFail: true}`,
		"func (a *API) Tag(ctx context.Context, id string, tags ...string) error",
		"a.Mock.Tag(ctx, id, tags...)",
		`map[string]any{"id": id, "tags": tags}`,
		"func (a *API) Unnamed(ctx context.Context, arg1 string, arg2 int) error",
		`map[string]any{"arg1": arg1, "a": arg2, "arg2": arg3}`,
		`map[string]any{"intercept": arg1, "Item": arg2}`,
		"func (a *API) Finish(ctx context.Context, arg1 bool) error",
		`map[string]any{"done": arg1}`,
		"func (a *API) Buckets(ctx context.Context) ([]driver.BucketInfo, error)",
		"func (a *API) Table(ctx context.Context, cfg driver2.TableConfig) error",
		"func (a *API) ByValue(ctx context.Context) error",
		"func (a *API) Watch(ctx context.Context) (<-chan Item, map[string][]*Item, error)",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("golden lacks %q", want)
		}
	}

	methods := strings.Count(text, "\nfunc (a *API) ")
	if n := strings.Count(text, "{\n\tctx, done := lifecycle.Boundary(ctx)\n\tdefer done()\n"); n != methods || n == 0 {
		t.Errorf("%d of %d methods set a boundary first", n, methods)
	}

	for _, absent := range []string{
		"Snapshot", "Restore", "ReconcileEngines", "Close", "Tick", "Generation", "Reconcile", "SetClock", "unexported",
	} {
		if strings.Contains(text, ") "+absent+"(") {
			t.Errorf("golden wraps %s, which must stay on Mock", absent)
		}
	}
}

// TestInterceptgenGoldenCompiles vets the arity fixture with its generated
// file, so the golden is known to compile against features/intercept.
func TestInterceptgenGoldenCompiles(t *testing.T) {
	cmd := exec.Command("go", "vet", "./testdata/arity")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go vet ./testdata/arity: %v\n%s", err, out)
	}
}

// TestInterceptgenRejects lists the fixtures generation must refuse.
func TestInterceptgenRejects(t *testing.T) {
	cases := []struct {
		fixture string
		want    error
		detail  string
	}{
		{"subclient", errSubClient, "Mock.Embedded"},
		{"subiface", errSubClient, "[]client.Session"},
		{"subgeneric", errSubClient, "map[string]*Pager[string]"},
		{"noreason", driverscan.ErrNoInterceptReason, "Mock.Get"},
		{"badarity", errArity, "Mock.Triple"},
		{"declared", errDeclared, "NewAPI"},
	}

	for _, tc := range cases {
		t.Run(tc.fixture, func(t *testing.T) {
			src, err := generate(target{dir: fixture(t, tc.fixture), service: tc.fixture})
			if !errors.Is(err, tc.want) {
				t.Fatalf("generate = %v, want %v", err, tc.want)
			}

			if !strings.Contains(err.Error(), tc.detail) {
				t.Errorf("error %q does not name %q", err, tc.detail)
			}

			if src != nil {
				t.Errorf("source returned with the error")
			}
		})
	}
}

// TestInterceptgenSkipsPackage: no exported ctx-first method left after the
// exclusions, and a marker on Mock that says why, means no generated file.
func TestInterceptgenSkipsPackage(t *testing.T) {
	src, err := generate(target{dir: fixture(t, "skipped"), service: "skipped"})
	if err != nil || src != nil {
		t.Fatalf("generate = %q, %v; want nothing", src, err)
	}
}

func TestInterceptgenHelper(t *testing.T) {
	cases := []struct {
		results []string
		want    string
	}{
		{nil, "Call0"},
		{[]string{"error"}, "CallE"},
		{[]string{"int"}, "Call1N"},
		{[]string{"*Item", "error"}, "Call1"},
		{[]string{"*Item", "bool"}, "Call2N"},
		{[]string{"[]Item", "string", "error"}, "Call2"},
		{[]string{"string", "string", "int", "error"}, "Call3"},
		{[]string{"string", "string", "string"}, ""},
		{[]string{"a", "b", "c", "d", "error"}, ""},
	}

	for _, tc := range cases {
		got, err := helper(tc.results)
		if got != tc.want || (tc.want == "") != errors.Is(err, errArity) {
			t.Errorf("helper(%v) = %q, %v; want %q", tc.results, got, err, tc.want)
		}
	}
}

// TestInterceptgenUpToDate is the guard for the generated provider files:
// every package that backs a factory field has the intercept_gen.go the
// generator writes today, and no stale one is left behind.
func TestInterceptgenUpToDate(t *testing.T) {
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}

	want, err := repoFiles(root)
	if err != nil {
		t.Fatalf("repoFiles: %v", err)
	}

	if len(want) == 0 {
		t.Fatal("no provider package to generate for")
	}

	for _, path := range sortedPaths(want) {
		got, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(got, want[path]) {
			t.Errorf("%s is missing or stale; run go generate ./...", rel(root, path))
		}
	}

	stale, err := staleFiles(root, want)
	if err != nil {
		t.Fatal(err)
	}

	for _, path := range stale {
		t.Errorf("%s is no longer generated; run go generate ./...", rel(root, path))
	}
}

// TestInterceptgenRunOne drives -dir on copies of the fixtures: it writes
// the golden, and removes a generated file from a package with nothing to
// intercept while leaving a hand-written one alone.
func TestInterceptgenRunOne(t *testing.T) {
	dir := copyFixture(t, "arity")

	if err := run(dir, ""); err != nil {
		t.Fatalf("run -dir: %v", err)
	}

	got, err := os.ReadFile(filepath.Join(dir, genFile))
	if err != nil {
		t.Fatal(err)
	}

	want, err := os.ReadFile(filepath.Join(fixture(t, "arity"), genFile))
	if err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(got, want) {
		t.Errorf("-dir output differs from the golden")
	}

	skipped := copyFixture(t, "skipped")
	gen := filepath.Join(skipped, genFile)

	if err := os.WriteFile(gen, []byte(header+"\n\npackage skipped\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := runOne(skipped, ""); err != nil {
		t.Fatalf("runOne: %v", err)
	}

	if _, err := os.Stat(gen); !os.IsNotExist(err) {
		t.Errorf("generated file in a skipped package was kept: %v", err)
	}

	if err := os.WriteFile(gen, []byte("package skipped\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := runOne(skipped, ""); err != nil {
		t.Fatalf("runOne: %v", err)
	}

	if _, err := os.Stat(gen); err != nil {
		t.Errorf("hand-written %s was removed: %v", genFile, err)
	}

	if err := runOne(t.TempDir(), ""); !errors.Is(err, errNoGoFiles) {
		t.Errorf("runOne on an empty directory = %v, want %v", err, errNoGoFiles)
	}

	if err := runOne(fixture(t, "noreason"), "x"); !errors.Is(err, driverscan.ErrNoInterceptReason) {
		t.Errorf("runOne on a bad marker = %v, want %v", err, driverscan.ErrNoInterceptReason)
	}
}

func copyFixture(t *testing.T, name string) string {
	t.Helper()

	src := fixture(t, name)
	dst := t.TempDir()

	entries, err := os.ReadDir(src)
	if err != nil {
		t.Fatal(err)
	}

	for _, e := range entries {
		if e.IsDir() || e.Name() == genFile {
			continue
		}

		data, err := os.ReadFile(filepath.Join(src, e.Name()))
		if err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(filepath.Join(dst, e.Name()), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return dst
}

// TestInterceptgenTargets builds a fake repo: labels come from
// docs/coverage by field name, then ignoring case, then the package name,
// which is also the label of a package the clouds share;
// one package backing fields of two services is refused; a stale generated
// file is found and a hand-written one is not.
func TestInterceptgenTargets(t *testing.T) {
	root := t.TempDir()

	write(t, root, "providers/aws/aws.go", `package aws

import (
	"github.com/stackshy/cloudemu/v2/providers/aws/one"
	"github.com/stackshy/cloudemu/v2/providers/aws/two"
	"github.com/stackshy/cloudemu/v2/providers/aws/three"
	"github.com/stackshy/cloudemu/v2/providers/shared"
)

type Provider struct {
	One   *one.Mock
	Two   *two.Mock
	Three *three.Mock
	Again *one.Mock
	Both  *shared.Mock
}
`)

	for _, prov := range []string{"azure", "gcp", "oci"} {
		write(t, root, "providers/"+prov+"/"+prov+".go", "package "+prov+"\n\ntype Provider struct{}\n")
	}

	write(t, root, "docs/coverage/coverage.json",
		`[{"service":"storage","providers":{"aws":"One"}},{"service":"twos","providers":{"aws":"TWO"}},`+
			`{"service":"both-aws","providers":{"aws":"Both"}}]`)

	got, err := collectTargets(root)
	if err != nil {
		t.Fatalf("collectTargets: %v", err)
	}

	labels := map[string]string{}
	for _, tg := range got {
		labels[filepath.Base(tg.dir)] = tg.service
	}

	want := map[string]string{"one": "storage", "two": "twos", "three": "three", "shared": "shared"}
	for pkg, label := range want {
		if labels[pkg] != label {
			t.Errorf("label of %s = %q, want %q (all: %v)", pkg, labels[pkg], label, labels)
		}
	}

	write(t, root, "docs/coverage/coverage.json",
		`[{"service":"storage","providers":{"aws":"One"}},{"service":"queue","providers":{"aws":"Again"}}]`)

	if _, err := collectTargets(root); !errors.Is(err, errLabelConflict) {
		t.Errorf("collectTargets with one package under two services = %v, want %v", err, errLabelConflict)
	}

	stalePath := write(t, root, "providers/aws/old/"+genFile, header+"\n\npackage old\n")
	write(t, root, "providers/aws/hand/"+genFile, "package hand\n")
	kept := write(t, root, "providers/aws/one/"+genFile, header+"\n\npackage one\n")

	stale, err := staleFiles(root, map[string][]byte{kept: nil})
	if err != nil {
		t.Fatal(err)
	}

	if len(stale) != 1 || stale[0] != stalePath {
		t.Errorf("staleFiles = %v, want [%s]", stale, stalePath)
	}
}

// TestInterceptgenRunRepo runs the whole-repo mode on a fake repo: it
// writes the target package's file, skips the package with nothing to
// intercept, removes a stale generated file and keeps a hand-written one.
func TestInterceptgenRunRepo(t *testing.T) {
	root := t.TempDir()

	write(t, root, "providers/aws/aws.go", `package aws

import (
	"github.com/stackshy/cloudemu/v2/providers/aws/one"
	"github.com/stackshy/cloudemu/v2/providers/aws/quiet"
)

type Provider struct {
	One   *one.Mock
	Quiet *quiet.Mock
}
`)

	for _, prov := range []string{"azure", "gcp", "oci"} {
		write(t, root, "providers/"+prov+"/"+prov+".go", "package "+prov+"\n\ntype Provider struct{}\n")
	}

	write(t, root, "docs/coverage/coverage.json", `[{"service":"storage","providers":{"aws":"One"}}]`)
	write(t, root, "providers/aws/one/one.go", `package one

import "context"

type Mock struct{}

func (m *Mock) Get(ctx context.Context, id string) error { return nil }
`)
	write(t, root, "providers/aws/quiet/quiet.go", "package quiet\n\n//cloudemu:nointercept only plumbing\ntype Mock struct{}\n\n"+
		"func (m *Mock) Name() string { return \"\" }\n")
	stale := write(t, root, "providers/aws/quiet/"+genFile, header+"\n\npackage quiet\n")
	hand := write(t, root, "providers/aws/hand/"+genFile, "package hand\n")

	written, removed, err := runRepo(root)
	if err != nil || written != 1 || removed != 1 {
		t.Fatalf("runRepo = %d written, %d removed, %v; want 1, 1, nil", written, removed, err)
	}

	src, err := os.ReadFile(filepath.Join(root, "providers/aws/one", genFile))
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(string(src), `config.Op{Service: "storage", Native: a.native, Operation: "Get", CanFail: true}`) {
		t.Errorf("generated file lacks the storage Get call:\n%s", src)
	}

	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("stale generated file kept: %v", err)
	}

	if _, err := os.Stat(hand); err != nil {
		t.Errorf("hand-written file removed: %v", err)
	}

	if written, removed, err = runRepo(root); err != nil || written != 1 || removed != 0 {
		t.Errorf("second runRepo = %d written, %d removed, %v; want 1, 0, nil", written, removed, err)
	}
}

func write(t *testing.T, root, rel, content string) string {
	t.Helper()

	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	return path
}
