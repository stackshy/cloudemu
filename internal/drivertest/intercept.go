package drivertest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/driverscan"
)

const (
	modulePath    = driverscan.ModulePath
	providersPath = modulePath + "/providers/"
	apiTypeName   = "API"
	mockFieldName = "Mock"
)

var (
	// errDenied is the answer of the deny-all interceptor to every call.
	errDenied   = errors.New("drivertest: denied by the interceptor")
	errNoModule = errors.New("drivertest: no root go.mod above the working directory")
)

// denyAll answers every call itself, so the provider never runs, and keeps
// each call it saw.
type denyAll struct {
	mu    sync.Mutex
	calls []config.Call
}

func (d *denyAll) Intercept(_ context.Context, c *config.Call, _ func(context.Context) error) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	d.calls = append(d.calls, *c)

	return errDenied
}

func (d *denyAll) take() []config.Call {
	d.mu.Lock()
	defer d.mu.Unlock()

	out := d.calls
	d.calls = nil

	return out
}

// RunEveryCallIntercepted builds a provider through newProvider with a
// deny-all interceptor, then calls every exported context-first method of
// every API field with zero arguments. Each call must reach the interceptor
// once, labeled with the cloud of the field's package
// (providers/<cloud>/...; a cloud-neutral package directly under providers/
// has the provider's cloud), the field's native label (natives[field], else
// the package name) and the method name, or the one its //cloudemu:name marker
// gives, and must stop there: a method with an error result returns the
// interceptor's error, and none runs the mock.
// Lifecycle plumbing and //cloudemu:nointercept methods are skipped. A field
// that holds a raw mock fails, also behind a driver interface.
func RunEveryCallIntercepted(t *testing.T, newProvider func(...config.Option) any, natives map[string]string) {
	t.Helper()

	deny := &denyAll{}
	provider := providerStruct(t, newProvider(config.WithInterceptors(deny)))
	fields := apiFields(provider)

	if len(fields) == 0 {
		t.Fatal("the provider has no API field")
	}

	for _, name := range rawMockFields(t, provider) {
		t.Errorf("%s holds a raw mock: the calls of the service never run the interceptors. Hold its API", name)
	}

	calls := 0

	for _, f := range fields {
		pkg := f.api.Type().Elem().PkgPath()

		cloud, _, inCloud := strings.Cut(strings.TrimPrefix(pkg, providersPath), "/")
		if !inCloud {
			cloud = path.Base(provider.Type().PkgPath())
		}

		native := natives[f.name]
		if native == "" {
			native = path.Base(pkg)
		}

		skip, renamed := noIntercept(t, pkg), renamedOps(t, pkg)

		for j := range f.api.NumMethod() {
			name := f.api.Type().Method(j).Name
			if driverscan.LifecycleMethod(name) || skip[name] || !ctxFirst(f.api.Method(j).Type()) {
				continue
			}

			op := name
			if as, ok := renamed[name]; ok {
				op = as
			}

			checkIntercepted(t, deny, f.api.Method(j), config.Op{Native: native, Operation: op}, cloud, f.name+"."+name)

			calls++
		}
	}

	t.Logf("%d driver methods on %d APIs stopped at the interceptor", calls, len(fields))
}

type apiField struct {
	name string
	api  reflect.Value
}

// apiFields returns the exported fields of the provider struct v that hold
// an API, directly or through an interface.
func apiFields(v reflect.Value) []apiField {
	var out []apiField

	for i := range v.NumField() {
		f, field := v.Field(i), v.Type().Field(i)
		if f.Kind() == reflect.Interface && !f.IsNil() {
			f = f.Elem()
		}

		if field.IsExported() && isAPI(f.Type()) && !f.IsNil() {
			out = append(out, apiField{name: field.Name, api: f})
		}
	}

	return out
}

// rawMockFields returns the exported fields of the provider struct v that hold
// the Mock of a provider package, whatever type the field has. A mock without
// a method the interceptors run on has no API and may stay.
func rawMockFields(t *testing.T, v reflect.Value) []string {
	t.Helper()

	var out []string

	for i := range v.NumField() {
		f, field := v.Field(i), v.Type().Field(i)
		if f.Kind() == reflect.Interface {
			f = f.Elem()
		}

		if !field.IsExported() || f.Kind() != reflect.Pointer || f.IsNil() {
			continue
		}

		pkg := f.Type().Elem().PkgPath()
		if f.Type().Elem().Name() != "Mock" || !strings.HasPrefix(pkg, providersPath) {
			continue
		}

		if runsInterceptors(f, noIntercept(t, pkg)) {
			out = append(out, field.Name)
		}
	}

	return out
}

// runsInterceptors reports whether mock has a method the interceptors run on.
func runsInterceptors(mock reflect.Value, skip map[string]bool) bool {
	for j := range mock.NumMethod() {
		if name := mock.Type().Method(j).Name; !driverscan.LifecycleMethod(name) && !skip[name] && ctxFirst(mock.Method(j).Type()) {
			return true
		}
	}

	return false
}

// checkIntercepted calls m and checks the deny-all interceptor stopped it.
func checkIntercepted(t *testing.T, deny *denyAll, m reflect.Value, want config.Op, cloud, where string) {
	t.Helper()

	out, panicked := callZero(m)
	if panicked != nil {
		t.Errorf("%s: the mock ran past the interceptor: %v", where, panicked)

		return
	}

	calls := deny.take()
	if len(calls) != 1 {
		t.Errorf("%s: the interceptor saw %d calls, want 1", where, len(calls))

		return
	}

	c := calls[0]
	if c.Cloud != cloud || c.Native != want.Native || c.Operation != want.Operation || c.Service == "" {
		t.Errorf("%s: interceptor saw cloud=%q service=%q native=%q op=%q, want cloud=%q native=%q op=%q",
			where, c.Cloud, c.Service, c.Native, c.Operation, cloud, want.Native, want.Operation)
	}

	checkCanFail(t, where, m.Type(), c.CanFail, out)
}

// checkCanFail checks the call's CanFail label against the method's results
// and, for a method with an error result, that it returned the deny error.
func checkCanFail(t *testing.T, where string, mt reflect.Type, labeled bool, out []reflect.Value) {
	t.Helper()

	canFail := mt.NumOut() > 0 && mt.Out(mt.NumOut()-1) == errorType
	if labeled != canFail {
		t.Errorf("%s: CanFail=%v, want %v", where, labeled, canFail)
	}

	if !canFail {
		return
	}

	if err, _ := out[len(out)-1].Interface().(error); !errors.Is(err, errDenied) {
		t.Errorf("%s returned %v, want the interceptor's error", where, err)
	}
}

// callZero calls m with context.Background() and the zero value of every
// other parameter. A panic is returned: with the chain in front, the mock
// never sees the zero arguments.
func callZero(m reflect.Value) (out []reflect.Value, panicked any) {
	mt := m.Type()
	in := []reflect.Value{reflect.ValueOf(context.Background())}

	last := mt.NumIn()
	if mt.IsVariadic() {
		last--
	}

	for k := 1; k < last; k++ {
		in = append(in, reflect.Zero(mt.In(k)))
	}

	defer func() { panicked = recover() }()

	return m.Call(in), nil
}

// CheckWiringUsesRawMocks walks everything the provider's fields hold,
// starting below each API at its mock, and fails on any API it reaches.
// Cross-service wiring takes the raw mock, so a call one service makes on
// another never runs the interceptors twice or fails a caller that only
// talked to the first service.
func CheckWiringUsesRawMocks(t *testing.T, provider any) {
	t.Helper()

	v := providerStruct(t, provider)

	// A value that points back at the provider, such as a discovery adapter,
	// reaches the fields through it; they are walked once, from here.
	w := &walker{seen: map[visit]bool{{ptr: v.Addr().Pointer(), typ: v.Addr().Type()}: true}}

	for i := range v.NumField() {
		f, name := v.Field(i), v.Type().Field(i).Name
		if f.Kind() == reflect.Interface && !f.IsNil() {
			f = f.Elem()
		}

		if isAPI(f.Type()) && !f.IsNil() {
			w.walk(f.Elem().FieldByName(mockFieldName), name+"."+mockFieldName)

			continue
		}

		w.walk(f, name)
	}

	for _, found := range w.found {
		t.Errorf("%s holds an API; wire the raw mock (.Mock)", found)
	}
}

type visit struct {
	ptr uintptr
	typ reflect.Type
}

// walker visits every value reachable through pointers, interfaces,
// structs (unexported fields too), slices, arrays and maps. Closures are
// opaque to reflection and are not followed.
type walker struct {
	seen  map[visit]bool
	found []string
}

func (w *walker) walk(v reflect.Value, at string) {
	if v.Kind() == reflect.Interface {
		if !v.IsNil() {
			w.walk(v.Elem(), at)
		}

		return
	}

	if v.Kind() == reflect.Struct {
		for i := range v.NumField() {
			w.walk(v.Field(i), at+"."+v.Type().Field(i).Name)
		}

		return
	}

	w.walkReference(v, at)
}

// walkReference walks a pointer, a map, a slice or an array.
func (w *walker) walkReference(v reflect.Value, at string) {
	if v.Kind() == reflect.Pointer {
		w.walkPointer(v, at)
	}

	if v.Kind() == reflect.Map {
		w.walkMap(v, at)
	}

	if v.Kind() == reflect.Slice || v.Kind() == reflect.Array {
		w.walkElems(v, at)
	}
}

func (w *walker) walkPointer(v reflect.Value, at string) {
	switch {
	case v.IsNil():
	case isAPI(v.Type()):
		w.found = append(w.found, at+" ("+v.Type().String()+")")
	case w.first(v):
		w.walk(v.Elem(), at)
	}
}

func (w *walker) walkMap(v reflect.Value, at string) {
	if v.IsNil() || !w.first(v) {
		return
	}

	for it := v.MapRange(); it.Next(); {
		w.walk(it.Key(), at+"{key}")
		w.walk(it.Value(), fmt.Sprintf("%s[%v]", at, it.Key()))
	}
}

// walkElems walks a slice or an array whose elements can hold a pointer. A
// slice's backing array is walked once.
func (w *walker) walkElems(v reflect.Value, at string) {
	if !composite(v.Type().Elem()) || (v.Kind() == reflect.Slice && (v.IsNil() || !w.first(v))) {
		return
	}

	for i := range v.Len() {
		w.walk(v.Index(i), fmt.Sprintf("%s[%d]", at, i))
	}
}

// first reports whether v's backing pointer is seen for the first time.
func (w *walker) first(v reflect.Value) bool {
	k := visit{ptr: v.Pointer(), typ: v.Type()}
	if w.seen[k] {
		return false
	}

	w.seen[k] = true

	return true
}

// composite reports whether a value of type t can hold a pointer.
func composite(t reflect.Type) bool {
	k := t.Kind()

	return k == reflect.Pointer || k == reflect.Interface || k == reflect.Struct || k == reflect.Slice ||
		k == reflect.Array || k == reflect.Map
}

// isAPI reports a provider package's generated *API type.
func isAPI(t reflect.Type) bool {
	if t.Kind() != reflect.Pointer || t.Elem().Kind() != reflect.Struct {
		return false
	}

	e := t.Elem()
	_, hasMock := e.FieldByName(mockFieldName)

	return e.Name() == apiTypeName && hasMock && strings.HasPrefix(e.PkgPath(), providersPath)
}

func providerStruct(t *testing.T, p any) reflect.Value {
	t.Helper()

	v := reflect.ValueOf(p)
	if v.Kind() != reflect.Pointer || v.IsNil() || v.Elem().Kind() != reflect.Struct {
		t.Fatalf("provider %T is not a pointer to a struct", p)
	}

	return v.Elem()
}

//nolint:gochecknoglobals // reflect types, computed once.
var (
	contextType = reflect.TypeFor[context.Context]()
	errorType   = reflect.TypeFor[error]()
)

func ctxFirst(mt reflect.Type) bool { return mt.NumIn() > 0 && mt.In(0) == contextType }

// noIntercept returns the Mock methods of the package marked
// //cloudemu:nointercept.
func noIntercept(t *testing.T, pkgPath string) map[string]bool {
	t.Helper()

	skip, err := driverscan.NoInterceptMethods(packageDir(t, pkgPath))
	if err != nil {
		t.Fatal(err)
	}

	return skip
}

// renamedOps returns the operation name of each method of the package marked
// //cloudemu:name.
func renamedOps(t *testing.T, pkgPath string) map[string]string {
	t.Helper()

	markers, err := driverscan.NameMarkers(packageDir(t, pkgPath))
	if err != nil {
		t.Fatal(err)
	}

	out := map[string]string{}
	for i := range markers {
		out[markers[i].Method] = markers[i].Arg
	}

	return out
}

// packageDir returns the folder of a package of the root module.
func packageDir(t *testing.T, pkgPath string) string {
	t.Helper()

	root, err := moduleRoot()
	if err != nil {
		t.Fatal(err)
	}

	return filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(pkgPath, modulePath+"/")))
}

// moduleRoot walks up from the working directory to the root go.mod.
func moduleRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}

	for {
		if b, err := os.ReadFile(filepath.Join(dir, "go.mod")); err == nil && strings.Contains(string(b), "module "+modulePath+"\n") {
			return dir, nil
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errNoModule
		}

		dir = parent
	}
}
