package insights

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
)

// TestNotificationIDNotReusedAfterRestore: a test notification sent after a
// restore gets a new id, and the one sent before stays readable by its id.
// The clock stands still, so only the id counter can tell the two apart.
func TestNotificationIDNotReusedAfterRestore(t *testing.T) {
	ctx := context.Background()
	opts := config.NewOptions(config.WithClock(config.NewFakeClock(time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC))))
	body := map[string]any{"alertType": "budget", "emailReceivers": []any{map[string]any{"name": "ops"}}}

	before := New(opts)

	first, err := before.CreateTestNotification("ag", body)
	if err != nil {
		t.Fatalf("first notification: %v", err)
	}

	snap, err := snapshottest.Take(ctx, before, snapshot.Options{IncludeBodies: true})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	after := New(opts)
	if err := after.Restore(ctx, snap); err != nil {
		t.Fatalf("restore: %v", err)
	}

	second, err := after.CreateTestNotification("ag", body)
	if err != nil {
		t.Fatalf("notification after restore: %v", err)
	}

	if second.ID == first.ID {
		t.Fatalf("notification after restore reused id %s", first.ID)
	}

	got, ok := after.TestNotificationByID(first.ID)
	if !ok || got.ActionGroupID != "ag" {
		t.Fatalf("notification %s after restore = %+v, %v; want the one sent before", first.ID, got, ok)
	}
}
