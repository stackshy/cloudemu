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
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	"github.com/stackshy/cloudemu/v2/providers/openshift/ocm"
)

// maxStoreScanDepth bounds the transitive struct walk holdsState performs: a
// field is stateful when state is reachable from its type within this many
// nested struct or pointer hops.
const maxStoreScanDepth = 4

// completenessRatchet lists the stateful services that are not Snapshottable
// yet, one "<provider>/<Field><TAB>debt<TAB><issue><TAB><owner commit>" line
// each. The commit that adds persistence removes its line; a line whose
// service is persisted, or whose issue is not open, fails.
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

	for key, p := range map[string]any{"aws/ocm": ocm.New(config.NewOptions()), "kubernetes": kubernetes.NewAPIServer()} {
		if typ := reflect.TypeOf(p); holdsState(typ, 0) && !typ.Implements(snapshottable) {
			missing[key] = typ.String()
		}
	}

	debt := readCompletenessRatchet(t)

	for _, key := range slices.Sorted(maps.Keys(missing)) {
		if _, ok := debt[key]; !ok {
			t.Errorf("%s (%s) holds state but is not Snapshottable: add persistence or a %s line naming its issue",
				key, missing[key], completenessRatchet)
		}
	}

	for _, key := range slices.Sorted(maps.Keys(debt)) {
		if _, ok := missing[key]; !ok {
			t.Errorf("%s lists %s, which is Snapshottable now: remove the line", completenessRatchet, key)
		}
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
		if _, excluded := guardExclude[key]; excluded || !holdsState(ft, 0) || ft.Implements(snapshottable) {
			continue
		}

		out[key] = ft.String()
	}

	return out
}

// readCompletenessRatchet parses testdata/completeness.txt and checks each
// line names an open issue.
func readCompletenessRatchet(t *testing.T) map[string]string {
	t.Helper()

	data, err := os.ReadFile(completenessRatchet)
	if err != nil {
		t.Fatal(err)
	}

	issues, err := servetest.Issues()
	if err != nil {
		t.Fatal(err)
	}

	out := map[string]string{}

	for i, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		if line == "" {
			continue
		}

		f := strings.Split(line, "\t")
		if len(f) != 4 || f[1] != "debt" || f[3] == "" {
			t.Errorf("%s:%d: want <provider>/<Field><TAB>debt<TAB><issue><TAB><owner commit>", completenessRatchet, i+1)

			continue
		}

		if issues[f[2]].Status != servetest.StatusOpen {
			t.Errorf("%s:%d: issue %s is not open in docs/architecture.md", completenessRatchet, i+1, f[2])
		}

		out[f[0]] = f[2]
	}

	return out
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
