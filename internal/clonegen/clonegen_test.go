package main

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/providers/aws"
	"github.com/stackshy/cloudemu/v2/providers/azure"
	"github.com/stackshy/cloudemu/v2/providers/gcp"
	"github.com/stackshy/cloudemu/v2/providers/oci"
)

var (
	rootOnce sync.Once
	rootDir  string
	rootErr  error
)

func repoRoot(t *testing.T) string {
	t.Helper()

	rootOnce.Do(func() { rootDir, rootErr = moduleRoot() })

	if rootErr != nil {
		t.Fatal(rootErr)
	}

	return rootDir
}

// TestClonegenGolden fails when a clone_gen.go is stale, missing, or left
// behind for a type no longer listed.
func TestClonegenGolden(t *testing.T) {
	root := repoRoot(t)

	files, err := generate(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}

	for rel, want := range files {
		got, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))

		switch {
		case want == nil:
			t.Errorf("%s: no type in %s asks for it: run go generate ./...", rel, typesFile)
		case err != nil:
			t.Errorf("%s: %v: run go generate ./...", rel, err)
		case !bytes.Equal(got, want):
			t.Errorf("%s is stale: run go generate ./...", rel)
		}
	}
}

func TestClonegenAllowlist(t *testing.T) {
	const pkg = modulePath + "/a"

	tests := []struct {
		name string
		text string
		want string
	}{
		{"value and pointer", pkg + ".*B\n" + pkg + ".A\n", ""},
		{"unsorted", pkg + ".B\n" + pkg + ".A\n", "sorted"},
		{"twice", pkg + ".*A\n" + pkg + ".A\n", "listed twice"},
		{"outside the module", "example.com/a.A\n", "want <import path>"},
		{"blank line", pkg + ".A\n\n" + pkg + ".B\n", "want <import path>"},
		{"no type", "github.com\n", "want <import path>"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "types.txt")
			if err := os.WriteFile(path, []byte(tc.text), filePerm); err != nil {
				t.Fatal(err)
			}

			_, err := readAllowlist(path)

			switch {
			case tc.want == "" && err != nil:
				t.Fatalf("readAllowlist: %v", err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Fatalf("readAllowlist: %v, want an error with %q", err, tc.want)
			}
		})
	}
}

// fixtureSrc has one field of every shape clonegen handles.
const fixtureSrc = `package fixture

import (
	"bytes"
	"encoding/json"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
)

type plain struct {
	N int
	S string
}

type withRef struct {
	Tags map[string]string
}

type node struct {
	Next *node
	Kids []*node
}

type Shapes struct {
	Name     string
	At       time.Time
	Plain    plain
	PlainPtr *plain
	Ref      withRef
	RefPtr   *withRef
	Tags     map[string]string
	Lists    map[string][]string
	Ptrs     map[string]*plain
	Slices   [][]int
	Arr      [2][]string
	Raw      json.RawMessage
	Node     *node
	Item     item
	Items    []item
	//clonegen:tree
	Doc map[string]any
	//clonegen:tree
	Any any
	Body   []byte //clonegen:share
	Object memstore.Body
	embedded
}

type embedded struct {
	Extra []string
}

type item struct {
	Labels map[string]string
}

func (i item) Clone() item { return i }

type Bad struct {
	Free any
}

type Locked struct {
	Mu sync.Mutex
}

type Chan struct {
	C chan int
}

type Unexported struct {
	B bytes.Buffer
}

type Named map[string][]string
`

const fixturePkg = modulePath + "/internal/clonegen/fixture"

// checkFixture type-checks fixtureSrc plus extra files in a package named
// fixture, with export data for its imports.
func checkFixture(t *testing.T, extra ...string) (*pkgInfo, error) {
	t.Helper()

	root := repoRoot(t)

	listed, err := goList(t.Context(), root, []string{"bytes", "encoding/json", "maps", "slices", "sync", "time", memstorePath})
	if err != nil {
		t.Fatal(err)
	}

	exports := map[string]string{}
	for _, p := range listed {
		exports[p.ImportPath] = p.Export
	}

	fset := token.NewFileSet()

	var files []*ast.File

	for i, src := range append([]string{fixtureSrc}, extra...) {
		f, err := parser.ParseFile(fset, fmt.Sprintf("f%d.go", i), src, parser.ParseComments)
		if err != nil {
			t.Fatalf("parse:\n%s\n%v", src, err)
		}

		files = append(files, f)
	}

	var errs []error

	conf := types.Config{
		Importer: importer.ForCompiler(fset, "gc", func(path string) (io.ReadCloser, error) { return os.Open(exports[path]) }),
		Error:    func(err error) { errs = append(errs, err) },
	}

	tpkg, _ := conf.Check(fixturePkg, fset, files, nil) // errors are collected in errs

	return &pkgInfo{path: fixturePkg, name: "fixture", relDir: "fixture", types: tpkg, files: files}, errors.Join(errs...)
}

// TestClonegenRender renders the fixture types, type-checks the output with
// them, and checks the code for each shape and each refusal.
func TestClonegenRender(t *testing.T) {
	p, err := checkFixture(t)
	if err != nil {
		t.Fatal(err)
	}

	src, err := render(p, []entry{
		{pkg: fixturePkg, name: "Named"},
		{pkg: fixturePkg, name: "Shapes", pointer: true},
		{pkg: fixturePkg, name: "node", pointer: true},
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := checkFixture(t, string(src)); err != nil {
		t.Fatalf("generated code does not compile: %v\n%s", err, src)
	}

	for _, want := range []string{
		"c.Tags = maps.Clone(c.Tags)",
		"c.Raw = slices.Clone(c.Raw)",
		"c.Doc, _ = memstore.CloneTree(c.Doc).(map[string]",
		"c.Any = memstore.CloneTree(c.Any)",
		"c.Node = c.Node.Clone()",
		"c.Item = c.Item.Clone()",
		"c.Ref.Tags = maps.Clone(c.Ref.Tags)",
		"c.embedded.Extra = slices.Clone(c.embedded.Extra)",
		"func (x Named) Clone() Named {",
		"func (x *node) Clone() *node {",
	} {
		if !strings.Contains(string(src), want) {
			t.Errorf("generated code lacks %q:\n%s", want, src)
		}
	}

	for _, unwanted := range []string{"c.Name", "c.At", "c.Plain =", "c.Body", "c.Object"} {
		if strings.Contains(string(src), unwanted) {
			t.Errorf("generated code copies %q, which a shallow copy already holds:\n%s", unwanted, src)
		}
	}
}

func TestClonegenRefuses(t *testing.T) {
	p, err := checkFixture(t)
	if err != nil {
		t.Fatal(err)
	}

	for name, want := range map[string]string{
		"Bad":        "tag the field //clonegen:tree or //clonegen:share",
		"Locked":     "stored values hold no lock or atomic",
		"Chan":       "stored values hold no channel, func or unsafe pointer",
		"Unexported": "give bytes.Buffer a Clone method",
		"Missing":    "type Missing not found",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := render(p, []entry{{pkg: fixturePkg, name: name, pointer: true}})
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("render %s: %v, want an error with %q", name, err, want)
			}
		})
	}
}

// TestCloneIsDeep fuzzes the Clone of every listed type through reflection:
// for random values, the clone equals the original and shares no map, slice
// or pointer with it (fields tagged //clonegen:share excepted), so changing
// the copy never changes the original.
func TestCloneIsDeep(t *testing.T) {
	root := repoRoot(t)

	entries, err := readAllowlist(filepath.Join(root, filepath.FromSlash(typesFile)))
	if err != nil {
		t.Fatal(err)
	}

	share := shareFields(t, root, entries)
	universe := reachable(reflect.TypeFor[aws.Provider](), reflect.TypeFor[azure.Provider](),
		reflect.TypeFor[gcp.Provider](), reflect.TypeFor[oci.Provider]())

	// A listed type nested in another keeps its own shared fields, since the
	// outer Clone calls the nested one.
	shareByType := map[reflect.Type]map[string]bool{}
	for _, e := range entries {
		if rt, ok := universe[e.key()]; ok {
			shareByType[rt] = share[e.key()]
		}
	}

	for _, e := range entries {
		t.Run(e.key(), func(t *testing.T) {
			rt, ok := universe[e.key()]
			if !ok {
				t.Fatalf("%s is not reachable from the provider types", e.key())
			}

			for seed := range uint64(200) {
				r := rand.New(rand.NewPCG(seed, 2))
				orig := reflect.New(rt)
				fill(r, orig.Elem(), 4)

				clone := callClone(orig, e.pointer)

				if !reflect.DeepEqual(orig.Interface(), clone.Interface()) {
					t.Fatalf("seed %d: clone differs from the original", seed)
				}

				if path := sharedRef(orig.Elem(), clone.Elem(), "x", shareByType); path != "" {
					t.Fatalf("seed %d: clone shares %s with the original", seed, path)
				}
			}
		})
	}
}

// callClone calls Clone on *T (pointer form) or T and returns a *T.
func callClone(orig reflect.Value, pointer bool) reflect.Value {
	if pointer {
		return orig.MethodByName("Clone").Call(nil)[0]
	}

	out := reflect.New(orig.Type().Elem())
	out.Elem().Set(orig.Elem().MethodByName("Clone").Call(nil)[0])

	return out
}

// shareFields returns, per listed type, its fields tagged //clonegen:share.
func shareFields(t *testing.T, root string, entries []entry) map[string]map[string]bool {
	t.Helper()

	pkgs, err := load(t.Context(), root, entries)
	if err != nil {
		t.Fatal(err)
	}

	out := map[string]map[string]bool{}

	for _, p := range pkgs {
		g := &gen{pkg: p}

		for _, e := range entries {
			if e.pkg != p.path {
				continue
			}

			out[e.key()] = map[string]bool{}

			for f, tag := range g.fieldTags(e.name) {
				if tag == tagShare {
					out[e.key()][f] = true
				}
			}
		}
	}

	return out
}

// reachable returns every named type reachable from roots through fields,
// elements and exported method signatures, keyed <pkg path>.<name>.
func reachable(roots ...reflect.Type) map[string]reflect.Type {
	out := map[string]reflect.Type{}
	seen := map[reflect.Type]bool{}

	var walk func(reflect.Type)

	walk = func(t reflect.Type) {
		if seen[t] {
			return
		}

		seen[t] = true

		if t.Name() != "" && t.PkgPath() != "" {
			out[t.PkgPath()+"."+t.Name()] = t
		}

		for i := range t.NumMethod() {
			walk(t.Method(i).Type)
		}

		for _, n := range next(t) {
			walk(n)
		}
	}

	for _, r := range roots {
		walk(r)
	}

	return out
}

func next(t reflect.Type) []reflect.Type {
	var out []reflect.Type

	switch t.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Chan:
		out = append(out, t.Elem())
	case reflect.Map:
		out = append(out, t.Key(), t.Elem())
	case reflect.Struct:
		for i := range t.NumField() {
			out = append(out, t.Field(i).Type)
		}
	case reflect.Func:
		for i := range t.NumIn() {
			out = append(out, t.In(i))
		}

		for i := range t.NumOut() {
			out = append(out, t.Out(i))
		}
	}

	if t.Kind() != reflect.Pointer && t.Kind() != reflect.Interface && t.Name() != "" {
		out = append(out, reflect.PointerTo(t))
	}

	return out
}

var (
	timeType = reflect.TypeFor[time.Time]()
	bodyType = reflect.TypeFor[memstore.Body]() // immutable, so clones share it
)

// fill sets v, unexported fields included, to random data. Maps, slices
// and pointers are nil a quarter of the time; interfaces, channels and funcs
// stay nil.
func fill(r *rand.Rand, v reflect.Value, depth int) {
	if v.Type() == timeType {
		v.Set(reflect.ValueOf(time.Unix(r.Int64N(1<<31), 0).UTC()))

		return
	}

	if v.Type() == bodyType {
		v.Set(reflect.ValueOf(memstore.NewBody([]byte{byte(r.IntN(100))})))

		return
	}

	switch v.Kind() {
	case reflect.Bool:
		v.SetBool(r.IntN(2) == 0)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(r.Int64N(100))
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		v.SetUint(r.Uint64N(100))
	case reflect.Float32, reflect.Float64:
		v.SetFloat(float64(r.IntN(100)))
	case reflect.String:
		v.SetString(fmt.Sprintf("s%d", r.IntN(100)))
	case reflect.Pointer, reflect.Map, reflect.Slice:
		fillRef(r, v, depth)
	case reflect.Array:
		for i := range v.Len() {
			fill(r, v.Index(i), depth)
		}
	case reflect.Struct:
		for i := range v.NumField() {
			f := v.Field(i)
			if !f.CanSet() {
				f = reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem() //nolint:gosec // test-only write of an unexported field
			}

			fill(r, f, depth)
		}
	}
}

func fillRef(r *rand.Rand, v reflect.Value, depth int) {
	if depth == 0 || r.IntN(4) == 0 {
		return
	}

	switch v.Kind() {
	case reflect.Pointer:
		p := reflect.New(v.Type().Elem())
		fill(r, p.Elem(), depth-1)
		v.Set(p)
	case reflect.Map:
		m := reflect.MakeMap(v.Type())

		for range r.IntN(4) {
			k, e := reflect.New(v.Type().Key()).Elem(), reflect.New(v.Type().Elem()).Elem()
			fill(r, k, depth-1)
			fill(r, e, depth-1)
			m.SetMapIndex(k, e)
		}

		v.Set(m)
	default:
		n := r.IntN(4)
		s := reflect.MakeSlice(v.Type(), n, n)

		for i := range n {
			fill(r, s.Index(i), depth-1)
		}

		v.Set(s)
	}
}

// sharedRef returns the path of the first map, slice or pointer a and b
// share, or "". share names, per listed struct type, the fields that may be
// shared.
func sharedRef(a, b reflect.Value, path string, share map[reflect.Type]map[string]bool) string {
	if a.Type() == timeType || a.Type() == bodyType {
		return ""
	}

	switch a.Kind() {
	case reflect.Pointer:
		if a.IsNil() {
			return ""
		}

		if a.Pointer() == b.Pointer() {
			return path
		}

		return sharedRef(a.Elem(), b.Elem(), "(*"+path+")", share)
	case reflect.Map:
		if a.IsNil() {
			return ""
		}

		if a.Pointer() == b.Pointer() {
			return path
		}

		for _, k := range a.MapKeys() {
			if p := sharedRef(a.MapIndex(k), b.MapIndex(k), fmt.Sprintf("%s[%v]", path, k), share); p != "" {
				return p
			}
		}
	case reflect.Slice:
		if a.Cap() > 0 && a.Pointer() == b.Pointer() {
			return path
		}

		return sharedElems(a, b, path, share)
	case reflect.Array:
		return sharedElems(a, b, path, share)
	case reflect.Struct:
		for i := range a.NumField() {
			name := a.Type().Field(i).Name
			if share[a.Type()][name] {
				continue
			}

			if p := sharedRef(a.Field(i), b.Field(i), path+"."+name, share); p != "" {
				return p
			}
		}
	case reflect.Interface:
		if !a.IsNil() && !b.IsNil() {
			return sharedRef(a.Elem(), b.Elem(), path, share)
		}
	}

	return ""
}

func sharedElems(a, b reflect.Value, path string, share map[reflect.Type]map[string]bool) string {
	for i := range a.Len() {
		if p := sharedRef(a.Index(i), b.Index(i), fmt.Sprintf("%s[%d]", path, i), share); p != "" {
			return p
		}
	}

	return ""
}
