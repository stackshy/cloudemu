package persist_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/persist"
)

// TestSnapshotServicesDiscovery checks the auto-discovery contract without a
// frozen golden list: for each provider factory, SnapshotServices() (which calls
// snapshot.Discover) must return exactly the set of keys an INDEPENDENT
// reflection over the concrete Provider computes.
//
// The expected set is computed by reflectSnapshotKeys, a separate reimplementation
// of the contract (exported, non-nil fields whose type implements Snapshottable,
// keyed by their snapshot tag). It deliberately does NOT call Discover, so the
// two only agree when Discover is correct. This still fails if Discover:
//   - skips a field that implements Snapshottable (missed service),
//   - returns a key for a field that does not implement it,
//   - derives the key from anything but the tag, or
//   - silently collapses two fields onto one key (collision).
//
// Because both sides recompute from the live struct, a NEW Snapshottable service
// grows both sets together and needs no edit here: parallel persist waves never
// touch this file.
func TestSnapshotServicesDiscovery(t *testing.T) {
	tests := []struct {
		provider string
		p        snapshotProvider
	}{
		{"aws", cloudemu.NewAWS()},
		{"azure", cloudemu.NewAzure()},
		{"gcp", cloudemu.NewGCP()},
		{"oci", cloudemu.NewOCI()},
	}

	for _, tc := range tests {
		discovered := snapServices(t, tc.p)
		got := asSet(keysOf(discovered))

		want, collisions := reflectSnapshotKeys(tc.p)
		if len(collisions) != 0 {
			t.Errorf("%s: independent reflection found colliding snapshot keys %v: two Provider fields share a tag",
				tc.provider, collisions)
		}

		if g, w := sortedSet(got), sortedSet(want); strings.Join(g, ",") != strings.Join(w, ",") {
			t.Errorf("%s SnapshotServices keys = %v, want (independently computed) %v", tc.provider, g, w)
		}

		for k := range got {
			if k != strings.ToLower(k) {
				t.Errorf("%s key %q is not lowercased (keys must be stable, case-normalized)", tc.provider, k)
			}
		}

		// A discovered value must never be nil: Snapshot would panic on it.
		for name, s := range discovered {
			if s == nil {
				t.Errorf("%s service %q discovered as nil", tc.provider, name)
			}
		}
	}
}

// snapshotProvider is the slice of a provider factory the discovery test needs:
// the auto-discovery entry point. Each of NewAWS/NewAzure/NewGCP/NewOCI satisfies
// it. reflectSnapshotKeys still reflects over the concrete value behind it.
type snapshotProvider interface {
	SnapshotServices() (snapshot.Services, error)
}

// snapServices returns p's snapshot services, failing the test when Discover
// refuses the provider struct.
func snapServices(t testing.TB, p snapshotProvider) persist.Services {
	t.Helper()

	s, err := p.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	return s
}

// TestSnapshotDiscoveryCatchesRegressions is the negative path: it proves the
// property assertion above would actually fire on a broken discovery, using
// hand-built fake providers whose expected behavior is known.
func TestSnapshotDiscoveryCatchesRegressions(t *testing.T) {
	// A missed service: reflectSnapshotKeys includes a Snapshottable field; a
	// hypothetical Discover that dropped it would produce a smaller set, and the
	// set comparison (via setsEqual) would report inequality.
	type provider struct {
		Alpha   fakeSnapshottable `snapshot:"alpha"` // implements -> "alpha"
		Beta    fakeSnapshottable `snapshot:"beta"`  // implements -> "beta"
		NotASvc int               // not Snapshottable -> ignored
	}

	keys, collisions := reflectSnapshotKeys(&provider{})
	if len(collisions) != 0 {
		t.Fatalf("unexpected collisions on clean fake provider: %v", collisions)
	}

	if want := map[string]struct{}{"alpha": {}, "beta": {}}; !setsEqual(keys, want) {
		t.Fatalf("reflectSnapshotKeys = %v, want %v", sortedSet(keys), sortedSet(want))
	}

	// (a) Missed service: a discovery that dropped "beta" must be caught.
	if setsEqual(keys, map[string]struct{}{"alpha": {}}) {
		t.Fatalf("setsEqual failed to detect a missing key — a dropped service would go unnoticed")
	}

	// (b) Extra / wrong key: a discovery that returned a key for NotASvc, or one
	// derived from the field name, must be caught.
	if setsEqual(keys, map[string]struct{}{"alpha": {}, "beta": {}, "notasvc": {}}) {
		t.Fatalf("setsEqual failed to detect an extra key")
	}

	if setsEqual(keys, map[string]struct{}{"Alpha": {}, "Beta": {}}) {
		t.Fatalf("setsEqual treated a casing difference as equal")
	}

	// (c) Collision: two fields with one tag. reflectSnapshotKeys flags it so the
	// main test's collision assertion fires, and Discover refuses it rather than
	// keeping one of the two.
	type colliding struct {
		Route53 fakeSnapshottable `snapshot:"route53"`
		DNS     fakeSnapshottable `snapshot:"route53"`
	}

	_, cc := reflectSnapshotKeys(&colliding{})
	if len(cc) == 0 {
		t.Fatalf("reflectSnapshotKeys did not report the shared route53 tag")
	}

	if _, _, err := snapshot.Discover(&colliding{}); err == nil {
		t.Fatal("Discover(&colliding{}) accepted two fields with one key")
	}
}

// TestSnapshotServicesOCIDiscovered documents that the OCI provider discovers its
// Snapshottable services even though it exposes them as driver interfaces:
// snapshot.Discover asserts on the runtime value behind each tagged field, so
// the concrete mocks that implement the interface (Identity, VCN, Monitoring)
// are picked up. Nil untagged service fields (not yet wired) contribute nothing.
func TestSnapshotServicesOCIDiscovered(t *testing.T) {
	got := snapServices(t, cloudemu.NewOCI())

	for _, want := range []string{"identity", "vcn", "monitoring"} {
		if _, ok := got[want]; !ok {
			t.Errorf("oci SnapshotServices missing %q; got keys %v", want, keysOf(got))
		}
	}

	for name, s := range got {
		if s == nil {
			t.Errorf("oci service %q discovered as nil", name)
		}
	}
}

// TestReadFileRejectsIncompatibleSchema is the load-compat guard: a document
// that is not a snapshot of FormatVersion is rejected with a clear error, not
// silently mis-restored. One from before format 6 says it is from an older
// build.
func TestReadFileRejectsIncompatibleSchema(t *testing.T) {
	dir := t.TempDir()

	for _, tc := range []struct {
		body string
		want error
		msg  string
	}{
		{`{"schemaVersion":2,"providers":{"aws":{"buckets":[{"name":"b"}]}}}`, persist.ErrOlderBuild, "written by an older build (schema 2)"},
		{`{"schemaVersion":1}`, persist.ErrOlderBuild, "written by an older build (schema 1)"},
		{`{"format":"cloudemu-snapshot","formatVersion":999}`, persist.ErrFormat, "this build reads"},
		{`{"format":"other","formatVersion":6}`, persist.ErrFormat, "this build reads"},
		{`{}`, persist.ErrFormat, "this build reads"},
	} {
		path := filepath.Join(dir, "snap.json")
		if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
			t.Fatal(err)
		}

		_, err := persist.ReadFile(path)
		if !errors.Is(err, tc.want) || !strings.Contains(err.Error(), tc.msg) {
			t.Fatalf("ReadFile(%s) = %v, want %v naming %q", tc.body, err, tc.want, tc.msg)
		}
	}
}

// reflectSnapshotKeys independently reproduces the auto-discovery contract that
// snapshot.Discover implements, so the discovery test can assert against a set it
// did not obtain from Discover. It reflects over the exported, non-nil struct
// fields of p and, for each whose type implements snapshot.Snapshottable, records
// the key in its snapshot tag. It uses reflect.Type.Implements (not a value type
// assertion, as Discover does) so the two are not the same code path. Any key
// produced by more than one field is reported in collisions rather than silently
// overwritten: the divergence a plain map would hide.
func reflectSnapshotKeys(p any) (keys map[string]struct{}, collisions []string) {
	keys = map[string]struct{}{}
	seen := map[string]int{}

	v := reflect.ValueOf(p)
	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return keys, collisions
		}

		v = v.Elem()
	}

	if v.Kind() != reflect.Struct {
		return keys, collisions
	}

	snapType := reflect.TypeOf((*snapshot.Snapshottable)(nil)).Elem()
	t := v.Type()

	for i := range t.NumField() {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}

		fv := v.Field(i)
		if (fv.Kind() == reflect.Pointer || fv.Kind() == reflect.Interface) && fv.IsNil() {
			continue
		}

		// Resolve an interface-typed field to the concrete value it holds, so a
		// mock exposed as a driver interface (every OCI service field) is
		// discovered by the same criterion as a concrete field.
		ft := fv.Type()
		if fv.Kind() == reflect.Interface {
			ft = fv.Elem().Type()
		}

		if !ft.Implements(snapType) {
			continue
		}

		key, _, _ := strings.Cut(f.Tag.Get("snapshot"), ",")
		seen[key]++
		keys[key] = struct{}{}
	}

	for k, n := range seen {
		if n > 1 {
			collisions = append(collisions, k)
		}
	}

	sort.Strings(collisions)

	return keys, collisions
}

// fakeSnapshottable is a minimal Snapshottable used only by the negative-path
// test to build fake provider structs with known field layouts.
type fakeSnapshottable struct{}

func (fakeSnapshottable) Snapshot(context.Context, bool) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}

func (fakeSnapshottable) Restore(context.Context, json.RawMessage) error { return nil }

func keysOf(m persist.Services) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}

	return out
}

func asSet(keys []string) map[string]struct{} {
	out := make(map[string]struct{}, len(keys))
	for _, k := range keys {
		out[k] = struct{}{}
	}

	return out
}

func sortedSet(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}

	sort.Strings(out)

	return out
}

func setsEqual(a, b map[string]struct{}) bool {
	if len(a) != len(b) {
		return false
	}

	for k := range a {
		if _, ok := b[k]; !ok {
			return false
		}
	}

	return true
}
