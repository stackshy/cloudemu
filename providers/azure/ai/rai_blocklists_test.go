package ai

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/azureai/driver"
)

func TestRaiBlocklistsAndItemsLifecycle(t *testing.T) {
	ctx := context.Background()
	src := newSnapshotTestMock()

	if _, err := src.CreateAccount(ctx, driver.AccountConfig{
		Name: "acct-1", ResourceGroup: "rg-1", Location: "eastus", Kind: "OpenAI",
	}); err != nil {
		t.Fatalf("create account: %v", err)
	}

	// Missing parent account fails.
	if _, err := src.CreateRaiBlocklist(ctx, driver.RaiBlocklistConfig{
		Account: "ghost", ResourceGroup: "rg-1", Name: "bl1",
	}); !errors.IsNotFound(err) {
		t.Fatalf("expected NotFound for missing account, got %v", err)
	}

	if _, err := src.ListRaiBlocklists(ctx, "rg-1", "ghost"); !errors.IsNotFound(err) {
		t.Fatalf("expected NotFound listing blocklists for missing account, got %v", err)
	}

	bl, err := src.CreateRaiBlocklist(ctx, driver.RaiBlocklistConfig{
		Account: "acct-1", ResourceGroup: "rg-1", Name: "bl1",
		Description: "blocked terms", Tags: map[string]string{"env": "dev"},
	})
	if err != nil {
		t.Fatalf("create blocklist: %v", err)
	}

	if bl.Description != "blocked terms" || bl.Tags["env"] != "dev" {
		t.Fatalf("unexpected blocklist: %+v", bl)
	}

	// Single item CRUD.
	if _, err := src.CreateRaiBlocklistItem(ctx, driver.RaiBlocklistItemConfig{
		Account: "acct-1", ResourceGroup: "rg-1", Blocklist: "bl1",
		Name: "item1", Pattern: "secret", IsRegex: false,
	}); err != nil {
		t.Fatalf("create item: %v", err)
	}

	// Batch add.
	if _, err := src.BatchAddRaiBlocklistItems(ctx, "rg-1", "acct-1", "bl1", []driver.RaiBlocklistItemConfig{
		{Name: "item2", Pattern: "foo.*bar", IsRegex: true},
		{Name: "item3", Pattern: "badword", IsRegex: false},
	}); err != nil {
		t.Fatalf("batch add: %v", err)
	}

	items, err := src.ListRaiBlocklistItems(ctx, "rg-1", "acct-1", "bl1")
	if err != nil || len(items) != 3 {
		t.Fatalf("list items: %v len=%d", err, len(items))
	}

	// Snapshot/restore keeps blocklists and items.
	raw, err := snapshottest.Take(ctx, src, snapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	dst := newSnapshotTestMock()
	if err := dst.Restore(ctx, raw); err != nil {
		t.Fatalf("restore: %v", err)
	}

	if got, err := dst.GetRaiBlocklistItem(ctx, "rg-1", "acct-1", "bl1", "item2"); err != nil || !got.IsRegex {
		t.Fatalf("restored item2 mismatch: %+v err=%v", got, err)
	}

	// Batch delete.
	if err := dst.BatchDeleteRaiBlocklistItems(ctx, "rg-1", "acct-1", "bl1", []string{"item1", "item3", "absent"}); err != nil {
		t.Fatalf("batch delete: %v", err)
	}

	items, err = dst.ListRaiBlocklistItems(ctx, "rg-1", "acct-1", "bl1")
	if err != nil || len(items) != 1 || items[0].Name != "item2" {
		t.Fatalf("after batch delete items=%+v err=%v", items, err)
	}

	// Deleting blocklist cascades items.
	if err := dst.DeleteRaiBlocklist(ctx, "rg-1", "acct-1", "bl1"); err != nil {
		t.Fatalf("delete blocklist: %v", err)
	}

	if _, err := dst.GetRaiBlocklistItem(ctx, "rg-1", "acct-1", "bl1", "item2"); !errors.IsNotFound(err) {
		t.Fatalf("expected item2 cascaded on blocklist delete, got %v", err)
	}
}
