package ec2

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
)

func newTestRIs(clock config.Clock) *ReservedInstances {
	return NewReservedInstances(config.NewOptions(config.WithClock(clock), config.WithRegion("us-east-1")))
}

// TestReservedInstancesSnapshot proves a purchase, a modification (with its
// retired source) and the client-token index survive a snapshot into a fresh
// state.
func TestReservedInstancesSnapshot(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	src := newTestRIs(clock)

	id, err := src.Purchase(&RIPurchaseInput{OfferingID: "649fd0c8-1yr-std-noupfront", InstanceCount: 2})
	if err != nil {
		t.Fatalf("Purchase: %v", err)
	}

	modID, err := src.Modify(&RIModifyInput{
		ClientToken: "tok", ReservedIDs: []string{id}, TargetConfigs: []RITargetConfig{{InstanceCount: 2, InstanceType: "t3.large"}},
	})
	if err != nil {
		t.Fatalf("Modify: %v", err)
	}

	raw, err := src.encodeState()
	if err != nil {
		t.Fatalf("encodeState: %v", err)
	}

	dst := newTestRIs(clock)
	if err := dst.loadState(raw); err != nil {
		t.Fatalf("loadState: %v", err)
	}

	list, now := dst.List()
	if len(list) != 2 {
		t.Fatalf("restored reservations = %d, want 2", len(list))
	}

	for _, ri := range list {
		if ri.ID == id && ri.EffectiveState(now) != riStateRetired {
			t.Fatalf("restored source state = %q, want retired", ri.EffectiveState(now))
		}
	}

	if mods := dst.Modifications([]string{modID}, nil); len(mods) != 1 || len(mods[0].Results) != 1 {
		t.Fatalf("restored modification = %+v", mods)
	}

	again, err := dst.Modify(&RIModifyInput{ClientToken: "tok", ReservedIDs: []string{id}, TargetConfigs: []RITargetConfig{{}}})
	if err != nil || again != modID {
		t.Fatalf("repeated client token after restore = %q, err %v, want %q", again, err, modID)
	}
}

// TestReservedInstancesCopies proves callers cannot change stored state and
// that concurrent purchases, reads and snapshots are safe.
func TestReservedInstancesCopies(t *testing.T) {
	s := newTestRIs(config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)))

	offs := s.Offerings()
	offs[1].PricingTiers[0].Price = -1

	if s.Offerings()[1].PricingTiers[0].Price < 0 {
		t.Fatal("stored offering changed through a returned copy")
	}

	var wg sync.WaitGroup

	for range 8 {
		wg.Add(3)

		go func() {
			defer wg.Done()

			if _, err := s.Purchase(&RIPurchaseInput{OfferingID: "649fd0c8-1yr-std-noupfront"}); err != nil {
				t.Errorf("Purchase: %v", err)
			}
		}()

		go func() {
			defer wg.Done()

			_, _ = s.List()
		}()

		go func() {
			defer wg.Done()

			if _, err := s.encodeState(); err != nil {
				t.Errorf("encodeState: %v", err)
			}
		}()
	}

	wg.Wait()

	if list, _ := s.List(); len(list) != 8 {
		t.Fatalf("reservations = %d, want 8", len(list))
	}
}

// TestReservedInstancesInEC2Snapshot proves the EC2 snapshot carries the
// region's reservations.
func TestReservedInstancesInEC2Snapshot(t *testing.T) {
	ctx := context.Background()
	opts := config.NewOptions(config.WithClock(config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))))
	src := New(opts)

	id, err := src.ReservedInstances().Purchase(&RIPurchaseInput{OfferingID: "649fd0c8-1yr-std-noupfront"})
	if err != nil {
		t.Fatalf("Purchase: %v", err)
	}

	raw, err := snapshottest.Take(ctx, src, snapshot.Options{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	dst := New(opts)
	if err := dst.Restore(ctx, raw); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	if list, _ := dst.ReservedInstances().List(); len(list) != 1 || list[0].ID != id {
		t.Fatalf("restored reservations = %+v, want %s", list, id)
	}
}
