package persist_test

import (
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	"github.com/stackshy/cloudemu/v2/providers/openshift/ocm"
)

// maxStoreScanDepth bounds the transitive struct walk holdsState performs: a
// field is stateful when state is reachable from its type within this many
// nested struct or pointer hops.
const maxStoreScanDepth = 4

// completenessRatchet listed the stateful services without persistence. Every
// one has it now, so the file is empty and a line in it fails.
const completenessRatchet = "testdata/completeness.txt"

// guardExclude lists provider fields (keyed "provider/Field") that hold state
// but are deliberately NOT persisted. It MUST stay empty unless a field
// genuinely holds only transient/derived state that must not survive a
// restart, and then only WITH a comment here justifying why. It is not an
// escape hatch for unfinished persistence work: a real stateful field belongs
// behind snapshot.Snapshottable, not in this list.
//
//nolint:gochecknoglobals // test fixture: an intentional, reviewed exclusion set.
var guardExclude = map[string]struct{}{}

// TestGuardSnapshotCompleteness keeps every stateful service in the snapshot:
// each exported field of the four provider factories, the OCM mock and the
// Kubernetes API server that holds state (a memstore, a sync.Map, an atomic,
// or a struct with a mutex plus a map or slice, within maxStoreScanDepth
// hops) must implement snapshot.Snapshottable, or a stop and start of the
// server silently drops that service's state. Interface-typed provider fields
// (every OCI service) are resolved to the concrete value they hold.
func TestGuardSnapshotCompleteness(t *testing.T) {
	missing := map[string]string{}

	roots := []struct {
		name string
		p    any
	}{
		{"aws", cloudemu.NewAWS()},
		{"azure", cloudemu.NewAzure()},
		{"gcp", cloudemu.NewGCP()},
		{"oci", cloudemu.NewOCI()},
	}

	for _, root := range roots {
		for key, typ := range unpersistedFields(t, root.name, root.p) {
			missing[key] = typ
		}
	}

	for key, p := range map[string]any{
		"aws/ocm": ocm.New(config.NewOptions()), "kubernetes": kubernetes.NewAPIServer(), "kubernetes/pki": kubernetes.NewPKI(),
	} {
		if typ := reflect.TypeOf(p); holdsState(typ, 0) && !typ.Implements(snapshottable) {
			missing[key] = typ.String()
		}
	}

	for _, key := range slices.Sorted(maps.Keys(missing)) {
		t.Errorf("%s (%s) holds state but is not Snapshottable: add persistence", key, missing[key])
	}

	if lines, err := os.ReadFile(completenessRatchet); err != nil || len(lines) != 0 {
		t.Errorf("%s has %d bytes (%v): it stays empty", completenessRatchet, len(lines), err)
	}

	if len(guardExclude) != 0 {
		t.Errorf("guardExclude has %d entr(ies): it stays empty", len(guardExclude))
	}
}

//nolint:gochecknoglobals // the interface type, computed once.
var snapshottable = reflect.TypeFor[snapshot.Snapshottable]()

// unpersistedFields returns the stateful exported fields of provider p that
// are not Snapshottable, keyed "<provider>/<Field>".
func unpersistedFields(t *testing.T, name string, p any) map[string]string {
	t.Helper()

	v := reflect.ValueOf(p)
	for v.Kind() == reflect.Pointer {
		v = v.Elem()
	}

	if v.Kind() != reflect.Struct {
		t.Fatalf("%s: provider is not a struct", name)
	}

	out := map[string]string{}
	pt := v.Type()

	for i := range pt.NumField() {
		f := pt.Field(i)
		if !f.IsExported() {
			continue
		}

		ft := f.Type
		if ft.Kind() == reflect.Interface {
			fv := v.Field(i)
			if fv.IsNil() {
				continue
			}

			ft = fv.Elem().Type()
		}

		key := name + "/" + f.Name
		if _, excluded := guardExclude[key]; excluded || !holdsState(unwrapAPI(ft), 0) || ft.Implements(snapshottable) {
			continue
		}

		out[key] = ft.String()
	}

	return out
}

// unwrapAPI returns the mock type a provider's generated API embeds, so the
// state walk counts its hops from the mock, or t itself for any other type.
func unwrapAPI(t reflect.Type) reflect.Type {
	e := t
	for e.Kind() == reflect.Pointer {
		e = e.Elem()
	}

	if e.Kind() != reflect.Struct || e.Name() != "API" {
		return t
	}

	if m, ok := e.FieldByName("Mock"); ok && m.Anonymous {
		return m.Type
	}

	return t
}

// holdsState reports whether state is reachable from type t within
// maxStoreScanDepth nested struct or pointer hops: a memstore, a sync.Map,
// an atomic, or a struct with a mutex plus a map or slice. It walks static
// types, so an interface type is opaque.
func holdsState(t reflect.Type, depth int) bool {
	if depth > maxStoreScanDepth || t == nil {
		return false
	}

	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	if isStateType(t) {
		return true
	}

	if t.Kind() != reflect.Struct {
		return false
	}

	locked, data := false, false

	for i := range t.NumField() {
		ft := t.Field(i).Type

		switch {
		case isStateType(ft):
			return true
		case ft == reflect.TypeFor[sync.Mutex]() || ft == reflect.TypeFor[sync.RWMutex]():
			locked = true
		case ft.Kind() == reflect.Map || ft.Kind() == reflect.Slice:
			data = true
		case ft.Kind() == reflect.Pointer || ft.Kind() == reflect.Struct:
			if holdsState(ft, depth+1) {
				return true
			}
		}
	}

	return locked && data
}

// isStateType reports a memstore, a sync.Map or a sync/atomic type.
func isStateType(t reflect.Type) bool {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	return strings.Contains(t.String(), "memstore.Store") || t == reflect.TypeFor[sync.Map]() || t.PkgPath() == "sync/atomic"
}

// TestCompletenessUnwrapsAPI: a provider field is the generated API that
// embeds the mock, one hop above it. The walk starts at the mock, so a store
// four hops below the mock is still found.
func TestCompletenessUnwrapsAPI(t *testing.T) {
	type hop4 struct{ store sync.Map }

	type hop3 struct{ next *hop4 }

	type hop2 struct{ next *hop3 }

	type hop1 struct{ next *hop2 }

	type Mock struct{ next *hop1 }

	type API struct {
		*Mock

		native string
	}

	api := reflect.TypeFor[*API]()

	if holdsState(api, 0) {
		t.Fatal("fixture: the store must be out of reach from the API itself")
	}

	if !holdsState(unwrapAPI(api), 0) {
		t.Fatal("a store four hops below the mock is not found through the API")
	}
}
