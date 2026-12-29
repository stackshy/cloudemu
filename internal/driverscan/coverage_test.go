package driverscan

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func write(t *testing.T, root, rel, content string) {
	t.Helper()

	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestDriverscanNoContextMethods(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "providers", "fake", "queue")

	write(t, root, "services/queue/driver/driver.go", `package driver

import "context"

type base interface{ Peek(id string) bool }

type Queue interface {
	base
	Send(ctx context.Context, id string) error
	RegisterHandler(id string)
}
`)
	write(t, root, "providers/fake/queue/queue.go", `package queue

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/queue/driver"
	gone "github.com/stackshy/cloudemu/v2/services/gone/driver"
)

type Mock struct{}

func (m *Mock) Send(ctx context.Context, id string) error { return nil }
func (m *Mock) RegisterHandler(id string)                 {}
func (m *Mock) SetClock(now func() int64)                 {}
`)
	write(t, root, "providers/fake/queue/peek.go", "package queue\n\nfunc (m *Mock) Peek(id string) bool { return false }\n")

	got, err := NoContextMethods(root, dir)
	if err != nil {
		t.Fatal(err)
	}

	names := make([]string, 0, len(got))
	for _, m := range got {
		names = append(names, m.File+":"+m.Name)
	}

	if want := []string{"peek.go:Peek", "queue.go:RegisterHandler"}; !reflect.DeepEqual(names, want) {
		t.Errorf("NoContextMethods = %v, want %v", names, want)
	}

	if _, err := NoContextMethods(root, filepath.Join(root, "missing")); err == nil {
		t.Error("NoContextMethods of a missing directory must fail")
	}

	write(t, root, "services/queue/driver/driver.go", "package driver\n\nfunc {")

	if _, err := NoContextMethods(root, dir); err == nil {
		t.Error("NoContextMethods must fail on a driver package that does not parse")
	}
}

func TestDriverscanOperationsOutsideDriver(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "providers", "fake", "queue")

	write(t, root, "services/queue/driver/driver.go", `package driver

import "context"

type Queue interface{ Send(ctx context.Context) error }
`)
	write(t, root, "providers/fake/queue/queue.go", `package queue

import (
	"context"

	_ "github.com/stackshy/cloudemu/v2/services/queue/driver"
)

type Mock struct{}

func (m *Mock) Send(ctx context.Context) error  { return nil }
func (m *Mock) Move(ctx context.Context) error { return nil }
func (m *Mock) SetClock(now func() int64)       {}

//cloudemu:nointercept probe
func (m *Mock) Peek(ctx context.Context) bool { return false }
`)

	got, err := OperationsOutsideDriver(root, dir)
	if err != nil {
		t.Fatal(err)
	}

	if len(got) != 1 || got[0].Name != "Move" {
		t.Errorf("OperationsOutsideDriver = %+v, want Move", got)
	}

	if _, err := OperationsOutsideDriver(root, filepath.Join(root, "missing")); err == nil {
		t.Error("OperationsOutsideDriver of a missing directory must fail")
	}
}

func TestDriverscanMockMarkers(t *testing.T) {
	dir := t.TempDir()

	write(t, dir, "mock.go", `package queue

//cloudemu:primary
type Other struct{}

// Mock is the store.
//
//cloudemu:nointercept no driver yet
type Mock struct{}

//cloudemu:nointercept probe
func (m *Mock) Peek() bool { return false }
`)

	got, err := MockMarkers(dir)
	if err != nil {
		t.Fatal(err)
	}

	want := []Marker{{Recv: "Mock", Kind: "nointercept", Arg: "no driver yet", File: "mock.go", Line: 8}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("MockMarkers = %+v, want %+v", got, want)
	}

	if _, err := MockMarkers(filepath.Join(dir, "missing")); err == nil {
		t.Error("MockMarkers of a missing directory must fail")
	}
}

func TestDriverscanUnplacedMocks(t *testing.T) {
	const src = `package fake

import (
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/fake/store"
	"github.com/stackshy/cloudemu/v2/providers/other/shared"
	"github.com/stackshy/cloudemu/v2/services/engine"
	qdriver "github.com/stackshy/cloudemu/v2/services/queue/driver"
)

type Provider struct {
	*engine.Mock
	Store, Second *store.Mock
	Shared        *shared.API
	Outside       *engine.API
	Engine        *engine.Engine
	Clock         config.Clock
	Built         qdriver.Queue
	Local         qdriver.Queue
	Unset         qdriver.Queue
	Name          string
}

func New() *Provider {
	p := &Provider{}
	q := store.New()
	p.Built = store.NewQueue()
	p.Local = q

	return p
}
`

	file, err := parser.ParseFile(token.NewFileSet(), "fake.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}

	if got, want := UnplacedMocks("root", file), []string{"Local", "Mock", "Outside"}; !reflect.DeepEqual(got, want) {
		t.Errorf("UnplacedMocks = %v, want %v", got, want)
	}

	dirs := ProviderMockDirsByField("root", file, ImportAliases(file))
	if store := filepath.Join("root", "providers", "fake", "store"); dirs["Store"] != store || dirs["Second"] != store {
		t.Errorf("ProviderMockDirsByField = %v, want Store and Second in %s", dirs, store)
	}
}
