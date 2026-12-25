package resourceexplorer2

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
)

func newTestMock(clock config.Clock) *Mock {
	return New(config.NewOptions(config.WithClock(clock), config.WithRegion("us-east-1"), config.WithAccountID("123456789012")))
}

// TestResourceExplorerSnapshot proves views, the region's index with its tags
// and the default view survive a snapshot into a fresh provider.
func TestResourceExplorerSnapshot(t *testing.T) {
	ctx := context.Background()
	clock := config.NewFakeClock(time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC))
	src := newTestMock(clock)

	idx, err := src.CreateIndex(map[string]string{"env": "prod"})
	if err != nil {
		t.Fatalf("CreateIndex: %v", err)
	}

	v, err := src.CreateView("kept", "service:s3", []string{"tags"}, map[string]string{"team": "a"})
	if err != nil {
		t.Fatalf("CreateView: %v", err)
	}

	if err := src.AssociateDefaultView(v.ARN); err != nil {
		t.Fatalf("AssociateDefaultView: %v", err)
	}

	raw, err := snapshottest.Take(ctx, src, snapshot.Options{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	dst := newTestMock(clock)
	if err := dst.Restore(ctx, raw); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	got, err := dst.GetView(v.ARN)
	if err != nil || got.QueryString != "service:s3" || got.Tags["team"] != "a" || !got.CreatedAt.Equal(v.CreatedAt) {
		t.Fatalf("restored view = %+v, err %v", got, err)
	}

	gotIdx, err := dst.GetIndex()
	if err != nil || gotIdx.ARN != idx.ARN || gotIdx.Tags["env"] != "prod" {
		t.Fatalf("restored index = %+v, err %v, want ARN %s", gotIdx, err, idx.ARN)
	}

	if dv := dst.DefaultView(); dv != v.ARN {
		t.Fatalf("restored default view = %q, want %q", dv, v.ARN)
	}

	if _, err := dst.CreateView("kept", "", nil, nil); err == nil {
		t.Fatal("restored view name must still be taken")
	}
}

// TestResourceExplorerDeletedIndexStaysDeleted proves a snapshot taken after
// DeleteIndex does not bring the bootstrapped index back.
func TestResourceExplorerDeletedIndexStaysDeleted(t *testing.T) {
	ctx := context.Background()
	clock := config.NewFakeClock(time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC))
	src := newTestMock(clock)

	idx, err := src.GetIndex()
	if err != nil {
		t.Fatalf("GetIndex: %v", err)
	}

	if _, _, err := src.DeleteIndex(idx.ARN); err != nil {
		t.Fatalf("DeleteIndex: %v", err)
	}

	raw, err := snapshottest.Take(ctx, src, snapshot.Options{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	dst := newTestMock(clock)
	if err := dst.Restore(ctx, raw); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	if got, err := dst.GetIndex(); err == nil {
		t.Fatalf("index came back after restore: %+v", got)
	}
}

// TestResourceExplorerCopies proves callers cannot change stored views and
// that concurrent tag writes and snapshots are safe.
func TestResourceExplorerCopies(t *testing.T) {
	ctx := context.Background()
	m := newTestMock(config.NewFakeClock(time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)))

	v, err := m.CreateView("copy", "", []string{"tags"}, map[string]string{"a": "1"})
	if err != nil {
		t.Fatalf("CreateView: %v", err)
	}

	v.Tags["a"] = "changed"
	v.Included[0] = "changed"

	got, _ := m.GetView(v.ARN)
	if got.Tags["a"] != "1" || got.Included[0] != "tags" {
		t.Fatalf("stored view changed through a returned copy: %+v", got)
	}

	var wg sync.WaitGroup

	for i := range 8 {
		wg.Add(2)

		go func() {
			defer wg.Done()

			_ = m.TagResource(v.ARN, map[string]string{"k": string(rune('a' + i))})
		}()

		go func() {
			defer wg.Done()

			if _, err := snapshottest.Take(ctx, m, snapshot.Options{}); err != nil {
				t.Errorf("Snapshot: %v", err)
			}
		}()
	}

	wg.Wait()
}
