package persist_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/persist"
)

// callsPerMethod is how often TestGuardVersionedGenerationTracksEveryChange
// calls each driver method, with other arguments each time.
const callsPerMethod = 15

// maxRounds is how often the methods of a service are called until one of them
// accepts its arguments and changes something.
const maxRounds = 200

// TestGuardVersionedGenerationTracksEveryChange proves on every
// snapshot.Versioned service that its state never changes without its
// generation: a save would skip the change. Each service holds the golden
// state. Every store and cell in it, nested ones and restored ones included,
// counts with the service's own counter, and every method that takes a context
// is called with arguments made from that state.
func TestGuardVersionedGenerationTracksEveryChange(t *testing.T) {
	noNetwork(t)

	snap, clock := goldenSnapshot(t)
	targets := goldenTargets(t, snap, config.WithClock(clock))

	if err := persist.Apply(t.Context(), snap, targets, nil); err != nil {
		t.Fatalf("restore the golden state: %v", err)
	}

	unsaved := unsavedFields(t)
	checked := 0

	for _, provider := range slices.Sorted(maps.Keys(targets)) {
		for _, key := range slices.Sorted(maps.Keys(targets[provider])) {
			svc, ok := targets[provider][key].(snapshot.Versioned)
			if !ok {
				continue
			}

			checked++

			t.Run(provider+"/"+key, func(t *testing.T) {
				counted(t, svc, unsaved)

				d := &driven{svc: svc, args: newArguments(snap.Providers[provider][key])}
				for range maxRounds {
					if d.run(t); d.changes > 0 {
						break
					}
				}

				counted(t, svc, unsaved)
				t.Logf("%d calls changed the state through %d methods: %v", d.changes, len(d.changedBy), slices.Sorted(maps.Keys(d.changedBy)))

				if d.changes == 0 {
					t.Error("no call changed the state, so nothing is proved")
				}
			})
		}
	}

	if checked == 0 {
		t.Fatal("found no Versioned service")
	}

	t.Logf("%d versioned services", checked)
}

// TestGenerationMissesNothing makes sure that the check finds a service that
// changes without its generation.
func TestGenerationMissesNothing(t *testing.T) {
	d := &driven{svc: &silent{}, args: newArguments(json.RawMessage(`{"a":"b"}`))}

	d.call(t, "Write")

	if len(d.missed) == 0 {
		t.Fatal("a change without a new generation was not found")
	}
}

// silent is a service whose Generation never moves.
type silent struct{ N int }

func (*silent) Generation() uint64 { return 1 }

func (s *silent) Snapshot(context.Context, snapshot.Options) (snapshot.Frozen, error) {
	return snapshot.Encoded(s)
}

func (*silent) Restore(context.Context, snapshot.Segment) error { return nil }

func (s *silent) Write(context.Context) { s.N++ }

var errNoNetwork = errors.New("this test has no network")

type offline struct{}

func (offline) RoundTrip(*http.Request) (*http.Response, error) { return nil, errNoNetwork }

// noNetwork keeps webhooks and other deliveries of the called methods inside
// the process.
func noNetwork(t *testing.T) {
	t.Helper()

	before := http.DefaultTransport
	http.DefaultTransport = offline{}

	t.Cleanup(func() { http.DefaultTransport = before })
}

// driven is one service whose methods are called.
type driven struct {
	svc       snapshot.Versioned
	args      *arguments
	state     []byte
	gen       uint64
	changes   int
	changedBy map[string]bool
	missed    []string
}

// isDriverMethod reports a method that a request reaches. All but a few Put
// methods take a context; those of the wiring do not.
func isDriverMethod(m reflect.Method) bool {
	if slices.Contains([]string{"Snapshot", "Restore", "Close", "Shutdown"}, m.Name) {
		return false
	}

	return m.Name == "Put" || m.Type.NumIn() > 1 && m.Type.In(1) == reflect.TypeFor[context.Context]()
}

func (d *driven) run(t *testing.T) {
	t.Helper()

	typ := reflect.TypeOf(d.svc)
	for i := range typ.NumMethod() {
		m := typ.Method(i)
		if !isDriverMethod(m) {
			continue
		}

		for range callsPerMethod {
			d.call(t, m.Name)
		}
	}

	for _, m := range d.missed {
		t.Error(m)
	}
}

// call calls one method and compares the state with the one before.
func (d *driven) call(t *testing.T, name string) {
	t.Helper()

	if d.state == nil {
		d.changedBy = map[string]bool{}
		d.gen, d.state = d.svc.Generation(), stateOf(t, d.svc)
	}

	invoke(t, d.svc, name, d.args)

	gen, state := d.svc.Generation(), stateOf(t, d.svc)
	if bytes.Equal(state, d.state) {
		d.gen = gen

		return
	}

	d.changes++
	d.changedBy[name] = true

	// A worker may have written between the two reads above.
	if gen == d.gen && d.svc.Generation() == d.gen {
		d.missed = append(d.missed, name+" changed the state and not the generation")
	}

	d.gen, d.state = gen, state
}

func stateOf(t *testing.T, s snapshot.Snapshottable) []byte {
	t.Helper()

	seg, err := snapshottest.Take(t.Context(), s, snapshot.Options{IncludeBodies: true})
	if err != nil {
		t.Fatal(err)
	}

	return seg.State
}

// invoke calls a method with made-up arguments. What it answers does not
// matter, and arguments no handler would let through may make it panic.
func invoke(t *testing.T, svc any, name string, args *arguments) {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()

	args.sparse = !args.sparse
	m := reflect.ValueOf(svc).MethodByName(name)
	in := make([]reflect.Value, m.Type().NumIn())

	for i := range in {
		if t := m.Type().In(i); t == reflect.TypeFor[context.Context]() {
			in[i] = reflect.ValueOf(ctx)
		} else {
			in[i] = args.value(t, "", 0)
		}
	}

	defer func() {
		if r := recover(); r != nil {
			t.Logf("%s: panic: %v", name, r)
		}
	}()

	if m.Type().IsVariadic() {
		m.CallSlice(in)
	} else {
		m.Call(in)
	}
}

// arguments makes values out of the strings of a saved state: the names, ids
// and settings that are in it, by the name of their field.
type arguments struct {
	rnd    *rand.Rand
	all    []string
	byName map[string][]string
	n      int
	// sparse leaves out most fields but the names: many calls refuse settings
	// that do not go together.
	sparse bool
}

func newArguments(state json.RawMessage) *arguments {
	a := &arguments{rnd: rand.New(rand.NewPCG(1, 2)), byName: map[string][]string{}} //nolint:gosec // the same arguments in every run

	var v any
	if err := json.Unmarshal(state, &v); err == nil {
		a.collect("", v)
	}

	return a
}

func (a *arguments) collect(name string, v any) {
	switch v := v.(type) {
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(v)) {
			a.all = append(a.all, k)
			a.collect(k, v[k])
		}
	case []any:
		for _, e := range v {
			a.collect(name, e)
		}
	case string:
		if len(v) < 300 {
			a.all = append(a.all, v)
			a.byName[plain(name)] = append(a.byName[plain(name)], v)
		}
	}
}

func plain(name string) string { return strings.ToLower(strings.ReplaceAll(name, "_", "")) }

const maxArgDepth = 5

func (a *arguments) value(t reflect.Type, name string, depth int) reflect.Value {
	v := reflect.New(t).Elem()

	if t == reflect.TypeFor[json.RawMessage]() {
		return reflect.ValueOf(json.RawMessage(fmt.Sprintf(`{"a":%d}`, a.rnd.IntN(100))))
	}

	switch t.Kind() {
	case reflect.String:
		v.SetString(a.text(name))
	case reflect.Bool:
		v.SetBool(a.rnd.IntN(2) == 0)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(int64(a.rnd.IntN(12)))
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		v.SetUint(uint64(a.rnd.IntN(12))) //nolint:gosec // small
	case reflect.Float32, reflect.Float64:
		v.SetFloat(float64(a.rnd.IntN(12)))
	case reflect.Pointer:
		if depth < maxArgDepth && (depth == 0 && t.Elem().Kind() == reflect.Struct || a.rnd.IntN(3) > 0) {
			v.Set(reflect.New(t.Elem()))
			v.Elem().Set(a.value(t.Elem(), name, depth+1))
		}
	case reflect.Slice:
		if depth < maxArgDepth {
			v.Set(reflect.Append(v, a.value(t.Elem(), name, depth+1)))
		}
	case reflect.Map:
		if depth < maxArgDepth {
			v.Set(reflect.MakeMap(t))

			for range 3 {
				key := a.value(t.Key(), name, depth+1)
				v.SetMapIndex(key, a.value(t.Elem(), key.String(), depth+1))
			}
		}
	case reflect.Struct:
		for i := range t.NumField() {
			if f := t.Field(i); f.IsExported() && depth < maxArgDepth && a.sets(f.Name) {
				v.Field(i).Set(a.value(f.Type, f.Name, depth+1))
			}
		}
	case reflect.Interface:
		if t.NumMethod() == 0 {
			v.Set(reflect.ValueOf(a.text(name)))
		}
	default:
	}

	return v
}

// sets reports whether a field gets a value.
func (a *arguments) sets(field string) bool {
	if a.sparse {
		return strings.HasSuffix(field, "Name") || a.rnd.IntN(6) == 0
	}

	return a.rnd.IntN(3) > 0
}

// text returns a new name, a value the state has under this name, any string of
// the state, or nothing.
func (a *arguments) text(name string) string {
	same := a.byName[plain(name)]

	switch p := a.rnd.IntN(10); {
	case p < 5 && len(same) > 0:
		return same[a.rnd.IntN(len(same))]
	case p < 7 && len(a.all) > 0:
		return a.all[a.rnd.IntN(len(a.all))]
	case p < 9:
		a.n++

		return fmt.Sprintf("made-up-%d", a.n)
	}

	return ""
}

// unsavedFields returns the fields that a snapshot leaves out on purpose, as
// <package>.<type>.<field>.
func unsavedFields(t *testing.T) map[string]bool {
	t.Helper()

	b, err := os.ReadFile("../internal/archguard/testdata/snapshot_coverage.txt")
	if err != nil {
		t.Fatal(err)
	}

	out := map[string]bool{}

	for line := range strings.Lines(string(b)) {
		field, _, _ := strings.Cut(line, "\t")
		out[field] = true
	}

	return out
}

// counted fails for every store and cell svc holds that does not count its
// writes with the counter of svc.
func counted(t *testing.T, svc snapshot.Versioned, unsaved map[string]bool) {
	t.Helper()

	w := &storeWalk{seen: map[uintptr]bool{}, stores: map[string]map[uintptr]bool{}, unsaved: unsaved}
	w.visit(reflect.ValueOf(svc), "")

	if w.counter == 0 {
		t.Error("it has no memstore.Counter")
	}

	if len(w.stores) == 0 {
		t.Error("it has no store")
	}

	for where, counters := range w.stores {
		if len(counters) != 1 || !counters[w.counter] {
			t.Errorf("%s does not count its writes with the counter of the service", where)
		}
	}
}

// storeWalk visits what a service holds, unexported fields too. It stops at
// interfaces, which lead to other services.
type storeWalk struct {
	seen    map[uintptr]bool
	unsaved map[string]bool
	stores  map[string]map[uintptr]bool // where stores are -> their counters
	counter uintptr
}

func (w *storeWalk) visit(v reflect.Value, where string) {
	switch v.Kind() {
	case reflect.Pointer:
		w.visitPointer(v, where)
	case reflect.Struct:
		w.visitStruct(v, where)
	case reflect.Map:
		for it := v.MapRange(); it.Next(); {
			w.visit(it.Value(), where)
		}
	case reflect.Slice, reflect.Array:
		if !holdsPointer(v.Type().Elem()) {
			return
		}

		for i := range v.Len() {
			w.visit(v.Index(i), where)
		}
	default:
	}
}

func (w *storeWalk) visitPointer(v reflect.Value, where string) {
	if v.IsNil() || w.seen[v.Pointer()] {
		return
	}

	w.seen[v.Pointer()] = true

	if name := v.Type().Elem().String(); name == "memstore.Counter" {
		w.counter = v.Pointer()
	} else if name != "config.Options" {
		w.visit(v.Elem(), where)
	}
}

func (w *storeWalk) visitStruct(v reflect.Value, where string) {
	t := v.Type()
	if strings.HasPrefix(t.String(), "memstore.Store[") || strings.HasPrefix(t.String(), "memstore.Cell[") {
		w.visitStore(v, where)

		return
	}

	if !strings.Contains(t.PkgPath(), "cloudemu") {
		return
	}

	pkg := strings.TrimPrefix(t.PkgPath(), "github.com/stackshy/cloudemu/v2/")

	for i := range t.NumField() {
		if field := pkg + "." + t.Name() + "." + t.Field(i).Name; !w.unsaved[field] {
			w.visit(v.Field(i), field)
		}
	}
}

func (w *storeWalk) visitStore(v reflect.Value, where string) {
	if w.stores[where] == nil {
		w.stores[where] = map[uintptr]bool{}
	}

	w.stores[where][v.FieldByName("counter").Pointer()] = true

	held := v.FieldByName("items")
	if !held.IsValid() {
		held = v.FieldByName("v")
	}

	w.visit(held, where)
}

// holdsPointer reports whether a copy of a t shares memory with it that a write
// can reach.
func holdsPointer(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Interface:
		return t != reflect.TypeFor[*time.Location]()
	case reflect.Array:
		return holdsPointer(t.Elem())
	case reflect.Struct:
		for i := range t.NumField() {
			if holdsPointer(t.Field(i).Type) {
				return true
			}
		}
	default:
	}

	return false
}
