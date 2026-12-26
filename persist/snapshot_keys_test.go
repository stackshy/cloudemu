package persist_test

import (
	"encoding/json"
	"flag"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
)

//nolint:gochecknoglobals // a test flag, read once per run.
var updateKeys = flag.Bool("update", false, "rewrite testdata/snapshot_keys.golden from the code")

const snapshotKeysGolden = "testdata/snapshot_keys.golden"

// TestGuardSnapshotKeys pins the name of every section a snapshot file
// holds, because a renamed key silently drops that data on the next restore
// of an older file. Lines are <provider>/<service> ("aws" for the global AWS
// services and OCM, "aws@<region>" for the regional ones). A change fails until the golden is rewritten with
// go test -run TestGuardSnapshotKeys ./persist -update, so it shows in review.
func TestGuardSnapshotKeys(t *testing.T) {
	got := strings.Join(snapshotKeys(t), "\n") + "\n"

	if *updateKeys {
		if err := os.WriteFile(snapshotKeysGolden, []byte(got), 0o644); err != nil { //nolint:gosec // a tracked text file
			t.Fatal(err)
		}

		return
	}

	want, err := os.ReadFile(snapshotKeysGolden)
	if err != nil {
		t.Fatal(err)
	}

	if got == string(want) {
		return
	}

	gotSet, wantSet := lineSet(got), lineSet(string(want))

	for _, k := range slices.Sorted(func(yield func(string) bool) {
		for k := range wantSet {
			if !gotSet[k] && !yield(k) {
				return
			}
		}
	}) {
		t.Errorf("snapshot key %s is gone: an older snapshot loses that data on restore", k)
	}

	for _, k := range slices.Sorted(func(yield func(string) bool) {
		for k := range gotSet {
			if !wantSet[k] && !yield(k) {
				return
			}
		}
	}) {
		t.Errorf("new snapshot key %s: run go test -run TestGuardSnapshotKeys ./persist -update", k)
	}
}

// snapshotKeys derives the keys the way serve writes them, from the snapshot
// tags on the provider structs: the AWS global services (OCM among them) under
// "aws" and the regional ones under "aws@<region>", as the region mux splits
// them, the Azure, GCP and OCI services, the Kubernetes data plane and its CA, and the
// top-level members of a bundle other than the header, the provider map and the
// end marker.
func snapshotKeys(t *testing.T) []string {
	t.Helper()

	var out []string

	add := func(prefix string, services map[string]snapshot.Snapshottable) {
		for k := range services {
			out = append(out, prefix+"/"+k)
		}
	}

	global, regional, err := snapshot.Discover(cloudemu.NewAWS())
	if err != nil {
		t.Fatal(err)
	}

	add("aws", global)
	add("aws@<region>", regional)
	add("azure", snapServices(t, cloudemu.NewAzure()))
	add("gcp", snapServices(t, cloudemu.NewGCP()))
	add("oci", snapServices(t, cloudemu.NewOCI()))

	k8s, err := kubernetes.NewTargets(true).Services()
	if err != nil {
		t.Fatal(err)
	}

	add("kubernetes", k8s)

	out = append(out, bundleMembers(t)...)

	slices.Sort(out)

	return out
}

func bundleMembers(t *testing.T) []string {
	t.Helper()

	bundle, err := persisttest.Export(t.Context(), nil, persist.Options{})
	if err != nil {
		t.Fatal(err)
	}

	var members map[string]json.RawMessage
	if err := json.Unmarshal(bundle, &members); err != nil {
		t.Fatal(err)
	}

	for _, k := range []string{"format", "formatVersion", "meta", "idCounter", "providers", "end"} {
		delete(members, k)
	}

	return slices.Collect(maps.Keys(members))
}

func lineSet(text string) map[string]bool {
	out := map[string]bool{}

	for l := range strings.SplitSeq(strings.TrimSuffix(text, "\n"), "\n") {
		if l != "" {
			out[l] = true
		}
	}

	return out
}
