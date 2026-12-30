package savingsplans

import (
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/savingsplans/driver"
)

// TestSavingsPlansSnapshot proves a plan, its tags, its queued-deleted state
// and the client-token index survive a snapshot into a fresh provider.
func TestSavingsPlansSnapshot(t *testing.T) {
	ctx := t.Context()
	src, clock := newTestStore(t)

	active, err := src.CreateSavingsPlan(ctx, &driver.CreateInput{
		OfferingID: storeTestOffering, Commitment: "2.5", ClientToken: "tok-1", Tags: map[string]string{"env": "prod"},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	queued, err := src.CreateSavingsPlan(ctx, &driver.CreateInput{
		OfferingID: storeTestOffering, Commitment: "1", PurchaseTime: clock.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("Create queued: %v", err)
	}

	if err := src.DeleteQueuedSavingsPlan(ctx, queued); err != nil {
		t.Fatalf("DeleteQueued: %v", err)
	}

	raw, err := snapshottest.Take(ctx, src, snapshot.Options{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	dst, _ := newTestStore(t)
	if err := dst.Restore(ctx, raw); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	got := describe(t, dst, active)
	if len(got) != 1 || got[0].Commitment != "2.5" || got[0].Tags["env"] != "prod" {
		t.Fatalf("restored plan = %+v", got)
	}

	if del := describe(t, dst, queued); len(del) != 1 || del[0].State != stateQueuedDeleted {
		t.Fatalf("restored queued-deleted plan = %+v", del)
	}

	again, err := dst.CreateSavingsPlan(ctx, &driver.CreateInput{OfferingID: storeTestOffering, Commitment: "2.5", ClientToken: "tok-1"})
	if err != nil || again != active {
		t.Fatalf("repeated client token after restore = %q, err %v, want %q", again, err, active)
	}
}

// TestSavingsPlansCopies proves callers cannot change stored plans and that
// concurrent tag writes, describes and snapshots are safe.
func TestSavingsPlansCopies(t *testing.T) {
	ctx := t.Context()
	s, _ := newTestStore(t)

	id, err := s.CreateSavingsPlan(ctx, &driver.CreateInput{OfferingID: storeTestOffering, Commitment: "1", Tags: map[string]string{"a": "1"}})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	view := describe(t, s)[0]
	view.Tags["a"] = "changed"
	view.ProductTypes[0] = "changed"

	if got := describe(t, s)[0]; got.Tags["a"] != "1" || got.ProductTypes[0] == "changed" {
		t.Fatalf("stored plan changed through a returned copy: %+v", got)
	}

	arn := view.ARN

	var wg sync.WaitGroup

	for i := range 8 {
		wg.Add(3)

		go func() {
			defer wg.Done()

			_ = s.TagResource(ctx, arn, map[string]string{"k": string(rune('a' + i))})
		}()

		go func() {
			defer wg.Done()

			_, _ = s.DescribeSavingsPlans(ctx, &driver.PlanFilter{IDs: []string{id}})
		}()

		go func() {
			defer wg.Done()

			if _, err := snapshottest.Take(ctx, s, snapshot.Options{}); err != nil {
				t.Errorf("Snapshot: %v", err)
			}
		}()
	}

	wg.Wait()
}
