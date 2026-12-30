package keyspaces

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	ksdriver "github.com/stackshy/cloudemu/v2/services/keyspaces/driver"
)

// The ttl and clientSideTimestamps enums hold only ENABLED, so a table that
// never enabled them records "" (not set) and GetTable omits the members. An
// explicit DISABLED is the documented default and records "" too, and once
// enabled neither setting can be turned off.
func TestTTLAndClientSideTimestampsTrackSet(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	mustKeyspace(t, m, "app")

	create := func(name, ttl, cst string) *ksdriver.Table {
		t.Helper()

		tbl, err := m.CreateTable(ctx, ksdriver.CreateTableConfig{
			KeyspaceName: "app", Name: name, SchemaDefinition: sampleSchema(),
			TTLStatus: ttl, ClientSideTimestamps: cst,
		})
		if err != nil {
			t.Fatalf("CreateTable %s: %v", name, err)
		}

		return tbl
	}

	check := func(name, wantTTL, wantCST string) {
		t.Helper()

		got, err := m.GetTable(ctx, "app", name)
		if err != nil {
			t.Fatalf("GetTable %s: %v", name, err)
		}

		if got.TTLStatus != wantTTL || got.ClientSideTimestamps != wantCST {
			t.Fatalf("%s: ttl=%q cst=%q, want ttl=%q cst=%q", name, got.TTLStatus, got.ClientSideTimestamps, wantTTL, wantCST)
		}
	}

	create("unset", "", "")
	check("unset", "", "")

	create("disabled", "DISABLED", "DISABLED")
	check("disabled", "", "")

	create("enabled", "ENABLED", "ENABLED")
	check("enabled", "ENABLED", "ENABLED")

	// Enabling later records the setting.
	if _, err := m.UpdateTable(ctx, ksdriver.UpdateTableConfig{
		KeyspaceName: "app", Name: "unset", TTLStatus: "ENABLED", ClientSideTimestamps: "ENABLED",
	}); err != nil {
		t.Fatalf("UpdateTable enable: %v", err)
	}

	check("unset", "ENABLED", "ENABLED")

	// DISABLED never turns an enabled setting back off.
	if _, err := m.UpdateTable(ctx, ksdriver.UpdateTableConfig{
		KeyspaceName: "app", Name: "enabled", TTLStatus: "DISABLED", ClientSideTimestamps: "DISABLED",
	}); err != nil {
		t.Fatalf("UpdateTable disable: %v", err)
	}

	check("enabled", "ENABLED", "ENABLED")
}

// A snapshot keeps whether each setting was set.
func TestSnapshotTracksTTLAndClientSideTimestamps(t *testing.T) {
	ctx := context.Background()
	src := newTestMock()
	mustKeyspace(t, src, "app")

	for name, status := range map[string]string{"plain": "", "on": "ENABLED"} {
		if _, err := src.CreateTable(ctx, ksdriver.CreateTableConfig{
			KeyspaceName: "app", Name: name, SchemaDefinition: sampleSchema(),
			TTLStatus: status, ClientSideTimestamps: status,
		}); err != nil {
			t.Fatalf("CreateTable %s: %v", name, err)
		}
	}

	raw, err := snapshottest.Take(ctx, src, snapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	dst := newTestMock()
	if err := dst.Restore(ctx, raw); err != nil {
		t.Fatalf("restore: %v", err)
	}

	for name, want := range map[string]string{"plain": "", "on": "ENABLED"} {
		got, err := dst.GetTable(ctx, "app", name)
		if err != nil {
			t.Fatalf("GetTable %s: %v", name, err)
		}

		if got.TTLStatus != want || got.ClientSideTimestamps != want {
			t.Fatalf("%s: ttl=%q cst=%q, want %q", name, got.TTLStatus, got.ClientSideTimestamps, want)
		}
	}
}
