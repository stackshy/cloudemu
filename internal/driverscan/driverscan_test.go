package driverscan

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"testing"
)

const storagePkg = ModulePath + "/services/storage/driver"

func TestDriverscanParseInterfaces(t *testing.T) {
	got, err := ParseInterfaces(filepath.Join("testdata", "driver"))
	if err != nil {
		t.Fatal(err)
	}

	want := []Interface{
		{Name: "Bucket", Doc: "Bucket stores objects.", Operations: []Operation{
			{Name: "GetObject", Doc: "GetObject reads an object."},
			{Name: "PutObject", Doc: "PutObject stores an object."},
			{Name: "Tag", Doc: "Tag sets tags."},
		}, Primary: true},
		{Name: "Grouped", Doc: "Group docs are used when the spec has none.", Operations: []Operation{{Name: "Ping"}}},
		{Name: "Tagger", Doc: "Tagger tags resources.", Operations: []Operation{{Name: "Tag", Doc: "Tag sets tags."}}},
	}

	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParseInterfaces:\n got %+v\nwant %+v", got, want)
	}
}

func TestDriverscanNativeInterfaces(t *testing.T) {
	fake := filepath.Join("testdata", "root", "providers", "fake")

	got, err := NativeInterfaces(filepath.Join(fake, "store"))
	if err != nil {
		t.Fatal(err)
	}

	want := []Interface{{Name: "Runner", Doc: "Runner runs documents.", Operations: []Operation{
		{Name: "RunDocument", Doc: "RunDocument runs one document."},
	}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("NativeInterfaces(store) = %+v, want %+v", got, want)
	}

	if got, err := NativeInterfaces(filepath.Join(fake, "queue")); err != nil || got != nil {
		t.Errorf("NativeInterfaces(queue) = %+v, %v; want nil, nil", got, err)
	}
}

func TestDriverscanMockMethodsWithSignatures(t *testing.T) {
	got, err := MockMethodsWithSignatures(filepath.Join("testdata", "mock"))
	if err != nil {
		t.Fatal(err)
	}

	ctxParam := Param{Name: "ctx", Type: "context.Context"}
	stdlib := map[string]string{"context": "context"}
	want := []Method{
		{
			Name: "GetObject", PtrRecv: true, CtxFirst: true, File: "mock.go",
			Params:  []Param{ctxParam, {Name: "bucket", Type: "string"}, {Name: "key", Type: "string"}},
			Results: []string{"*storagedriver.Object", "error"},
			Imports: map[string]string{"context": "context", "storagedriver": storagePkg},
		},
		{
			Name: "Lookup", CtxFirst: true, File: "mock.go",
			Params:  []Param{{Type: "context.Context"}, {Type: "string"}},
			Results: []string{"time.Duration", "bool"},
			Imports: map[string]string{"context": "context", "time": "time"},
		},
		{
			Name: "NotCtx", PtrRecv: true, File: "other.go",
			Params:  []Param{{Name: "ctx", Type: "fakectx.Context"}},
			Results: []string{"error"},
			Imports: map[string]string{"fakectx": "example.com/fakectx"},
		},
		{
			Name: "Pair", PtrRecv: true, CtxFirst: true, File: "other.go",
			Params:  []Param{{Name: "ctx", Type: "stdctx.Context"}, {Name: "n", Type: "int"}},
			Results: []string{"string", "string", "error"},
			Imports: map[string]string{"stdctx": "context"},
		},
		{
			Name: "Probe", PtrRecv: true, CtxFirst: true, File: "mock.go",
			Params: []Param{ctxParam}, Results: []string{"bool"}, Imports: stdlib,
		},
		{
			Name: "Put", PtrRecv: true, CtxFirst: true, Variadic: true, File: "mock.go",
			Params:  []Param{ctxParam, {Name: "opts", Type: "...storagedriver.Option"}},
			Results: []string{"error"},
			Imports: map[string]string{"context": "context", "storagedriver": storagePkg},
		},
		{
			Name: "SetClock", PtrRecv: true, File: "mock.go",
			Params: []Param{{Name: "c", Type: "Clock"}}, Imports: map[string]string{},
		},
	}

	if len(got) != len(want) {
		t.Fatalf("got %d methods, want %d: %+v", len(got), len(want), got)
	}

	for i := range want {
		if !reflect.DeepEqual(got[i], want[i]) {
			t.Errorf("method %d:\n got %+v\nwant %+v", i, got[i], want[i])
		}
	}
}

func TestDriverscanMethodMarkers(t *testing.T) {
	got, err := MethodMarkers(filepath.Join("testdata", "mock"))
	if err != nil {
		t.Fatal(err)
	}

	want := []Marker{
		{Recv: "Mock", Method: "GetObject", Kind: "operation", Arg: "lro", File: "mock.go", Line: 14},
		{Recv: "Mock", Method: "Probe", Kind: "nointercept", Arg: "route probe", File: "mock.go", Line: 21},
		{Recv: "Mock", Method: "Lookup", Kind: "nointercept", File: "mock.go", Line: 29},
		{Recv: "Other", Method: "Run", Kind: "operation", Arg: "lro", File: "mock.go", Line: 38},
	}

	if !reflect.DeepEqual(got, want) {
		t.Errorf("MethodMarkers:\n got %+v\nwant %+v", got, want)
	}
}

func parseFactory(t *testing.T) *ast.File {
	t.Helper()

	file, err := parser.ParseFile(token.NewFileSet(), filepath.Join("testdata", "root", "providers", "fake", "fake.go"), nil, 0)
	if err != nil {
		t.Fatal(err)
	}

	return file
}

func TestDriverscanFactory(t *testing.T) {
	file := parseFactory(t)

	fields := StructFields(file, ProviderStruct)
	wantFields := []Field{
		{"Store", "store"}, {"Queue", "qdriver"}, {"Blob", "blobdriver"},
		{"Shared", "shared"}, {"Unset", "store"}, {"Nilled", "store"},
	}

	if !reflect.DeepEqual(fields, wantFields) {
		t.Errorf("StructFields = %+v, want %+v", fields, wantFields)
	}

	built := ConstructedFields(file)
	wantBuilt := map[string]bool{"Store": true, "Shared": true, "Queue": true, "Blob": true}

	if !reflect.DeepEqual(built, wantBuilt) {
		t.Errorf("ConstructedFields = %v, want %v", built, wantBuilt)
	}

	aliases := ImportAliases(file)
	for name, path := range map[string]string{
		"thing":      "example.com/thing/v3",
		"cloudemu":   ModulePath,
		"config":     ModulePath + "/config",
		"qdriver":    ModulePath + "/services/queue/driver",
		"blobdriver": ModulePath + "/services/blob/driver",
		"container":  "google.golang.org/api/container/v1",
	} {
		if aliases[name] != path {
			t.Errorf("ImportAliases[%q] = %q, want %q", name, aliases[name], path)
		}
	}

	root := filepath.Join("testdata", "root")
	store := filepath.Join(root, "providers", "fake", "store")
	dirs := ProviderMockDirsByField(root, file, aliases)
	wantDirs := map[string]string{
		"Store": store, "Unset": store, "Nilled": store,
		"Queue": filepath.Join(root, "providers", "fake", "queue"),
		"Blob":  store,
		// A mock of another cloud's directory still backs its field.
		"Shared": filepath.Join(root, "providers", "other", "shared"),
	}

	if !reflect.DeepEqual(dirs, wantDirs) {
		t.Errorf("ProviderMockDirsByField = %v, want %v", dirs, wantDirs)
	}

	if fn := FindFunc(file, "New"); fn == nil || fn.Recv != nil {
		t.Errorf("FindFunc(New) = %v", fn)
	}

	if fn := FindFunc(file, "Missing"); fn != nil {
		t.Errorf("FindFunc(Missing) = %v, want nil", fn)
	}
}

func TestDriverscanEmbeddedPackages(t *testing.T) {
	const src = `package queue

type Backend interface {
	qdriver.Queue
	tags.Tagger
	Local
	Purge(ctx context.Context) error
}

type Other struct{ qdriver.Queue }`

	file, err := parser.ParseFile(token.NewFileSet(), "queue.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}

	if got, want := EmbeddedPackages(file, "Backend"), []string{"qdriver", "tags"}; !reflect.DeepEqual(got, want) {
		t.Errorf("EmbeddedPackages = %v, want %v", got, want)
	}

	if got := EmbeddedPackages(file, "Other"); got != nil {
		t.Errorf("EmbeddedPackages of a struct = %v, want none", got)
	}
}

func TestDriverscanResolveField(t *testing.T) {
	root := filepath.Join("testdata", "root")
	surfaces := []Surface{
		{Service: "blob", Operations: []Operation{{Name: "GetObject"}, {Name: "PutObject"}}},
		// The fake provider has a dedicated queue mock, so the store mock never implements queue.
		{Service: "queue", Operations: []Operation{{Name: "GetObject"}}},
		{Service: "empty"},
	}

	for _, tc := range []struct{ pkg, want string }{
		{ModulePath + "/services/queue/driver", "queue"},
		{ModulePath + "/providers/fake/store", "blob"},
		{ModulePath + "/providers/fake/queue", ""},
		{ModulePath + "/providers/other/shared", ""},
		{ModulePath + "/config", ""},
	} {
		if got := ResolveField(root, "fake", tc.pkg, surfaces); got != tc.want {
			t.Errorf("ResolveField(%s) = %q, want %q", tc.pkg, got, tc.want)
		}
	}

	tie := []Surface{
		{Service: "b", Operations: []Operation{{Name: "PutObject"}}},
		{Service: "a", Operations: []Operation{{Name: "GetObject"}}},
	}
	if got := ImplementedService(filepath.Join(root, "providers", "fake", "store"), tie); got != "b" {
		t.Errorf("ImplementedService on a tie = %q, want the first surface %q", got, "b")
	}
}

func TestDriverscanDriverServiceName(t *testing.T) {
	for _, tc := range []struct {
		path, want string
		ok         bool
	}{
		{ModulePath + "/services/blob/driver", "blob", true},
		{ModulePath + "/services/blob/driver/sub", "", false},
		{ModulePath + "/services/a/b/driver", "", false},
		{ModulePath + "/providers/aws/s3", "", false},
	} {
		got, ok := DriverServiceName(tc.path)
		if got != tc.want || ok != tc.ok {
			t.Errorf("DriverServiceName(%s) = %q, %v; want %q, %v", tc.path, got, ok, tc.want, tc.ok)
		}
	}
}

func TestDriverscanMockMethods(t *testing.T) {
	got := MockMethods(filepath.Join("testdata", "root", "providers", "fake", "store"))
	want := map[string]bool{"GetObject": true, "PutObject": true, "flush": true, "Extra": true}

	if !reflect.DeepEqual(got, want) {
		t.Errorf("MockMethods = %v, want %v", got, want)
	}

	if !Covers(got, []Operation{{Name: "GetObject"}, {Name: "PutObject"}}) {
		t.Error("Covers: store methods must cover GetObject and PutObject")
	}

	if Covers(got, []Operation{{Name: "GetObject"}, {Name: "Send"}}) {
		t.Error("Covers: store methods must not cover Send")
	}

	if MockMethods(filepath.Join("testdata", "missing")) != nil {
		t.Error("MockMethods of a missing directory must be nil")
	}
}
