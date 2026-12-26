package persist_test

import (
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/persist"
)

// corruptState is valid JSON that no service writes as its state.
const corruptState = `42`

// TestApplyReportsEveryBadService: when no service of the golden state can be
// read, an unknown service and a provider without a target included, the error
// names all of them.
func TestApplyReportsEveryBadService(t *testing.T) {
	snap, clock := goldenSnapshot(t)
	targets := goldenTargets(t, snap, config.WithClock(clock))

	var want []string

	for provider, ps := range snap.Providers {
		ps.Services["ghost"] = json.RawMessage(`{}`)

		for key := range ps.Services {
			ps.Services[key] = json.RawMessage(corruptState)
			want = append(want, provider+"/"+key+": ")
		}
	}

	snap.Providers["other"] = persist.ProviderState{}
	want = append(want, "other: ")

	var failed *persist.RestoreError
	if err := persist.Apply(t.Context(), snap, targets, nil); !errors.As(err, &failed) {
		t.Fatalf("Apply = %v, want a RestoreError", err)
	}

	slices.Sort(want)

	if len(failed.Failures) != len(want) {
		t.Errorf("%d failures, want %d", len(failed.Failures), len(want))
	}

	for _, prefix := range want {
		if !slices.ContainsFunc(failed.Failures, func(err error) bool { return strings.HasPrefix(err.Error(), prefix) }) {
			t.Errorf("no failure starts with %q", prefix)
		}
	}
}

// TestRestoreFailsOnUnknownService: a state that holds a service the provider
// does not have fails naming it, and one whose services all exist restores.
func TestRestoreFailsOnUnknownService(t *testing.T) {
	ctx := t.Context()

	src := cloudemu.NewAWS()
	if err := src.S3.CreateBucket(ctx, "kept"); err != nil {
		t.Fatal(err)
	}

	ps, err := persist.Export(ctx, snapServices(t, src), persist.Options{})
	if err != nil {
		t.Fatal(err)
	}

	if err := persist.Restore(ctx, snapServices(t, cloudemu.NewAWS()), &ps); err != nil {
		t.Fatalf("restore with known services: %v", err)
	}

	ps.Services["ghostservice"] = json.RawMessage(`{"anything":true}`)

	err = persist.Restore(ctx, snapServices(t, cloudemu.NewAWS()), &ps)
	if err == nil || !strings.Contains(err.Error(), "ghostservice: unknown service") {
		t.Fatalf("restore with an unknown service = %v, want an error naming it", err)
	}
}

// TestGuardRestoreAllOrNothing: for every provider of the golden state, a
// restore whose first, middle or last service is corrupt fails naming that
// service only, and the providers that already run hold what they held: serve
// restores into a set built off to the side, and the sets share no state.
func TestGuardRestoreAllOrNothing(t *testing.T) {
	snap, clock := goldenSnapshot(t)
	live := goldenTargets(t, snap, config.WithClock(clock))

	if err := persist.RestoreAll(t.Context(), snap, live); err != nil {
		t.Fatalf("restore the golden state: %v", err)
	}

	before := exportBytes(t, live)

	for provider, ps := range snap.Providers {
		keys := slices.Sorted(maps.Keys(ps.Services))

		for _, key := range []string{keys[0], keys[len(keys)/2], keys[len(keys)-1]} {
			good := ps.Services[key]
			ps.Services[key] = json.RawMessage(corruptState)
			err := persist.RestoreAll(t.Context(), snap, goldenTargets(t, snap, config.WithClock(clock)))
			ps.Services[key] = good

			var failed *persist.RestoreError
			if !errors.As(err, &failed) || len(failed.Failures) != 1 ||
				!strings.HasPrefix(failed.Failures[0].Error(), provider+"/"+key+": ") {
				t.Errorf("restore with a corrupt %s/%s = %v, want one failure naming it", provider, key, err)
			}
		}
	}

	if after := exportBytes(t, live); after != before {
		t.Error("a failed restore changed the providers that run")
	}
}

// exportBytes returns the state of targets without the shared id counter,
// which building a provider moves.
func exportBytes(t *testing.T, targets map[string]persist.Services) string {
	t.Helper()

	snap, err := persist.ExportAll(t.Context(), targets, persist.Options{IncludeAssets: true})
	if err != nil {
		t.Fatal(err)
	}

	for name, ps := range snap.Providers {
		ps.IDCounter = 0
		snap.Providers[name] = ps
	}

	b, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}

	return string(b)
}
