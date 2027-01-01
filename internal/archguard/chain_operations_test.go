package archguard

import (
	"cmp"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/driverscan"
)

// TestGuardNoOperationOutsideChain keeps the driver interfaces complete: what
// code under server/ calls on a provider is declared by an interface of a
// driver package the provider imports. It type-checks server/ and follows
// every selected method. One declared by a provider type, or by an interface
// outside services/ that a provider of the same cloud satisfies, is a site
// when the provider method takes a context and no driver interface declares
// it. The way out is //cloudemu:nointercept <reason> on the method.
// Ratchet testdata/chain_operations.txt, keyed by package directory and
// operation: these operations run on the chain, but only an interface of the
// handler declares them.
func TestGuardNoOperationOutsideChain(t *testing.T) {
	s := repo(t)

	checkRatchetClasses(t, "chain_operations", outsideSites(t, s, mockDirs(t, s)), classDebt)
}

// TestNoOperationOutsideChainCatches proves the guard finds a call through an
// interface of the handler and one on the provider itself, accepts a driver
// operation and a marked method, and fails on a new call and a stale line.
func TestNoOperationOutsideChainCatches(t *testing.T) {
	files := map[string]string{
		"services/queue/driver/driver.go": `package driver

import "context"

type Queue interface{ Send(ctx context.Context) error }
`,
		"providers/aws/queue/queue.go": `package queue

import (
	"cmp"
	"context"

	"github.com/stackshy/cloudemu/v2/services/queue/driver"
)

var _ driver.Queue = (*Mock)(nil)

type Mock struct{}

func (m *Mock) Send(ctx context.Context) error { return nil }
func (m *Mock) Tag(ctx context.Context) error  { return nil }
func (m *Mock) Move(ctx context.Context) error { return nil }

//cloudemu:nointercept a lookup of the gate
func (m *Mock) Peek(ctx context.Context) error { return nil }
`,
		"server/aws/queue/handler.go": `package queue

import (
	"cmp"
	"context"

	provider "github.com/stackshy/cloudemu/v2/providers/aws/queue"
	"github.com/stackshy/cloudemu/v2/services/queue/driver"
)

type tagger interface{ Tag(ctx context.Context) error }

type peeker interface{ Peek(ctx context.Context) error }

type other interface{ Tag(ctx context.Context) error; Close() }

func serve(ctx context.Context, q driver.Queue, m *provider.Mock, o other) {
	_ = q.Send(ctx)
	_ = q.(tagger).Tag(ctx)
	_ = q.(peeker).Peek(ctx)
	_ = m.Move(ctx)
	_ = o.Tag(ctx)
}
`,
	}

	s := &source{root: t.TempDir(), fset: token.NewFileSet(), files: slices.Sorted(maps.Keys(files)),
		parsed: map[string]*ast.File{}, text: map[string][]byte{}}

	for rel, text := range files {
		file := filepath.Join(s.root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	sites := outsideSites(t, s, []string{"providers/aws/queue"})

	keys := make([]string, 0, len(sites))
	for _, at := range sites {
		keys = append(keys, at.key)
	}

	if want := []string{"server/aws/queue:Move", "server/aws/queue:Tag"}; !slices.Equal(keys, want) {
		t.Fatalf("sites = %v, want %v", keys, want)
	}

	line := func(key string) ratchetLine {
		return ratchetLine{Path: key, Class: classDebt, Issue: "H1", Note: "H1-def-driverless-providers", Count: 1}
	}

	for name, tc := range map[string]struct {
		lines []ratchetLine
		want  string
	}{
		"listed":     {[]ratchetLine{line(keys[0]), line(keys[1])}, ""},
		"new call":   {[]ratchetLine{line(keys[0])}, "new chain_operations site server/aws/queue:Tag"},
		"stale line": {[]ratchetLine{line(keys[0]), line(keys[1]), line("server/aws/queue:Gone")}, "stale line server/aws/queue:Gone"},
	} {
		problems, _ := compareRatchet("chain_operations", tc.lines, sites)
		if tc.want == "" && len(problems) != 0 || tc.want != "" && (len(problems) != 1 || !strings.Contains(problems[0], tc.want)) {
			t.Errorf("%s: problems = %v, want %q", name, problems, tc.want)
		}
	}
}

// providerOps are the exported methods of a provider's Mock, and those of them
// the chain wraps although no driver interface declares them.
type providerOps struct {
	all, outside map[string]bool
}

// outsideSites returns a site, keyed by package directory and operation, for
// each call under server/ of an operation of the providers in mocks that is
// outside their driver interfaces.
func outsideSites(t *testing.T, s *source, mocks []string) []site {
	t.Helper()

	providers := map[string]providerOps{}

	for _, dir := range mocks {
		abs := filepath.Join(s.root, filepath.FromSlash(dir))

		methods, err := driverscan.OperationsOutsideDriver(s.root, abs)
		if err != nil {
			t.Fatal(err)
		}

		ops := providerOps{all: driverscan.MockMethods(abs), outside: map[string]bool{}}
		for _, m := range methods {
			ops.outside[m.Name] = true
		}

		providers[dir] = ops
	}

	dirs := map[string]bool{}
	for _, rel := range prodFiles(s.files, []string{"server/"}) {
		dirs[path.Dir(rel)] = true
	}

	st := newServerTypes(s, "services/", "providers/")

	var out []site

	for _, dir := range slices.Sorted(maps.Keys(dirs)) {
		files, err := st.parse(dir)
		if err != nil {
			t.Fatal(err)
		}

		out = append(out, outsideCalls(st, dir, files, providers)...)
	}

	return out
}

// outsideCalls returns the sites of the package dir, sorted by key and place.
func outsideCalls(st *serverTypes, dir string, files map[string]*ast.File, providers map[string]providerOps) []site {
	info := &types.Info{Selections: map[*ast.SelectorExpr]*types.Selection{}}
	st.check(st.src.fset, modulePath+"/"+dir, files, info)

	var out []site

	for sel, picked := range info.Selections {
		fn, ok := picked.Obj().(*types.Func)
		if ok && fn.Pkg() != nil && outsideDriver(fn, dir, providers) {
			pos := st.src.fset.Position(sel.Pos())
			file := strings.TrimPrefix(filepath.ToSlash(pos.Filename), filepath.ToSlash(st.src.root)+"/")
			out = append(out, site{key: dir + ":" + fn.Name(), pos: fmt.Sprintf("%s:%d", file, pos.Line)})
		}
	}

	slices.SortFunc(out, func(a, b site) int { return cmp.Or(cmp.Compare(a.key, b.key), cmp.Compare(a.pos, b.pos)) })

	return out
}

// outsideDriver reports whether the method fn, selected in the server package
// dir, is an operation no driver interface of its provider declares. When the
// provider of the same service satisfies the interface, no other one counts.
func outsideDriver(fn *types.Func, dir string, providers map[string]providerOps) bool {
	own := "providers/" + strings.TrimPrefix(dir, "server/")
	if ops, ok := providers[own]; ok && declaredFor(fn, dir, own, ops.all) {
		return ops.outside[fn.Name()]
	}

	for provider, ops := range providers {
		if ops.outside[fn.Name()] && declaredFor(fn, dir, provider, ops.all) {
			return true
		}
	}

	return false
}

// declaredFor reports whether the method fn, selected in the server package
// dir, may run on provider: it is a method of a type of provider, or of an
// interface outside services/ whose methods the provider's Mock all has.
func declaredFor(fn *types.Func, dir, provider string, methods map[string]bool) bool {
	from := strings.TrimPrefix(fn.Pkg().Path(), modulePath+"/")
	if from == provider {
		return true
	}

	iface, ok := fn.Signature().Recv().Type().Underlying().(*types.Interface)
	if !ok || strings.HasPrefix(from, "services/") || cloudOf(dir) != cloudOf(provider) {
		return false
	}

	for i := range iface.NumMethods() {
		if !methods[iface.Method(i).Name()] {
			return false
		}
	}

	return true
}

// cloudOf returns the cloud of a package directory: gcp for server/gcp/gke.
func cloudOf(dir string) string {
	parts := strings.Split(dir, "/")
	if len(parts) < 2 { //nolint:mnd // tree and cloud
		return ""
	}

	return parts[1]
}
