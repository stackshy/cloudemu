package savingsplans

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
)

// TestSavingsPlansSnapshot proves a plan, its tags, its queued-deleted state
// and the client-token index survive a snapshot into a fresh provider.
func TestSavingsPlansSnapshot(t *testing.T) {
	ctx := context.Background()
	src, clock := newTestStore(t)

	active, err := src.Create(&CreateInput{
		OfferingID: storeTestOffering, Commitment: "2.5", ClientToken: "tok-1", Tags: map[string]string{"env": "prod"},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	queued, err := src.Create(&CreateInput{OfferingID: storeTestOffering, Commitment: "1", PurchaseTime: clock.Now().Add(time.Hour)})
	if err != nil {
		t.Fatalf("Create queued: %v", err)
	}

	if err := src.DeleteQueued(queued); err != nil {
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

	got := dst.Describe(&PlanFilter{IDs: []string{active}})
	if len(got) != 1 || got[0].Commitment != "2.5" || got[0].Tags["env"] != "prod" {
		t.Fatalf("restored plan = %+v", got)
	}

	if del := dst.Describe(&PlanFilter{IDs: []string{queued}}); len(del) != 1 || del[0].State != stateQueuedDeleted {
		t.Fatalf("restored queued-deleted plan = %+v", del)
	}

	again, err := dst.Create(&CreateInput{OfferingID: storeTestOffering, Commitment: "2.5", ClientToken: "tok-1"})
	if err != nil || again != active {
		t.Fatalf("repeated client token after restore = %q, err %v, want %q", again, err, active)
	}
}

// TestSavingsPlansCopies proves callers cannot change stored plans and that
// concurrent tag writes, describes and snapshots are safe.
func TestSavingsPlansCopies(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStore(t)

	id, err := s.Create(&CreateInput{OfferingID: storeTestOffering, Commitment: "1", Tags: map[string]string{"a": "1"}})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	view := s.Describe(&PlanFilter{})[0]
	view.Tags["a"] = "changed"
	view.ProductTypes[0] = "changed"

	if got := s.Describe(&PlanFilter{})[0]; got.Tags["a"] != "1" || got.ProductTypes[0] == "changed" {
		t.Fatalf("stored plan changed through a returned copy: %+v", got)
	}

	arn := view.ARN

	var wg sync.WaitGroup

	for i := range 8 {
		wg.Add(3)

		go func() {
			defer wg.Done()

			_ = s.Tag(arn, map[string]string{"k": string(rune('a' + i))})
		}()

		go func() {
			defer wg.Done()

			_ = s.Describe(&PlanFilter{IDs: []string{id}})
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
