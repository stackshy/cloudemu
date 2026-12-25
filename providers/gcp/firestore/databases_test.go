package firestore

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

func TestDatabaseRegistry(t *testing.T) {
	ctx := context.Background()
	m := New(config.NewOptions())
	m.RegisterDatabase("p", "named")

	if err := m.CreateTable(ctx, driver.TableConfig{Name: "p\x00named\x00c", PartitionKey: "id"}); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	raw, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	restored := New(config.NewOptions())
	if err := restored.Restore(ctx, raw); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	for key, want := range map[[2]string]bool{{"p", "(default)"}: true, {"p", "named"}: true, {"other", "named"}: false} {
		if got := restored.DatabaseExists(key[0], key[1]); got != want {
			t.Errorf("DatabaseExists%v = %v, want %v", key, got, want)
		}
	}

	restored.DropDatabase("p", "named")

	tables, err := restored.ListTables(ctx)
	if err != nil || len(tables) != 0 || restored.DatabaseExists("p", "named") {
		t.Errorf("after drop: tables %q, err %v", tables, err)
	}
}
