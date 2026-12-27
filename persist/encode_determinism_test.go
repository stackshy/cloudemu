package persist_test

import (
	"bytes"
	"context"
	"maps"
	"slices"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/persist"
)

// encodePasses is how often each service is encoded. A slice built from a map of
// two entries keeps its order in half of the passes, so two passes would often
// miss it.
const encodePasses = 16

// TestGuardEncodeIsDeterministic encodes every service of the restored golden
// state again and again without a write in between: the bytes are equal every
// time, so a save can tell an unchanged service from a changed one.
func TestGuardEncodeIsDeterministic(t *testing.T) {
	snap, clock := goldenSnapshot(t)
	targets := goldenTargets(t, snap, config.WithClock(clock))

	if err := persist.Apply(t.Context(), snap, targets, nil); err != nil {
		t.Fatalf("restore the golden state: %v", err)
	}

	for provider, services := range targets {
		for key, svc := range services {
			if name := provider + "/" + key; !encodesTheSame(t, name, svc) {
				t.Errorf("%s encodes one state to different bytes: sort the slices it builds from maps", name)
			}
		}
	}
}

// encodesTheSame reports whether every encode of svc gives the same bytes.
func encodesTheSame(t *testing.T, name string, svc snapshot.Snapshottable) bool {
	t.Helper()

	var first []byte

	for i := range encodePasses {
		seg, err := snapshottest.Take(t.Context(), svc, snapshot.Options{IncludeBodies: true})
		if err != nil {
			t.Fatalf("snapshot %s: %v", name, err)
		}

		if i == 0 {
			first = seg.State
		} else if !bytes.Equal(first, seg.State) {
			return false
		}
	}

	return true
}

// mapOrderService encodes a map as a slice in map order, the mistake
// TestGuardEncodeIsDeterministic is there to find.
type mapOrderService map[string]bool

func (s mapOrderService) Snapshot(context.Context, snapshot.Options) (snapshot.Frozen, error) {
	return snapshot.Encoded(slices.Collect(maps.Keys(s)))
}

func (mapOrderService) Restore(context.Context, snapshot.Segment) error { return nil }

func TestEncodesTheSameFindsMapOrder(t *testing.T) {
	svc := mapOrderService{}
	for _, k := range []string{"a", "b", "c", "d", "e", "f"} {
		svc[k] = true
	}

	if encodesTheSame(t, "map order", svc) {
		t.Fatal("a slice in map order passed as deterministic")
	}
}
