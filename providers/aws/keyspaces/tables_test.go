package keyspaces

import (
	"context"
	"testing"

	ksdriver "github.com/stackshy/cloudemu/v2/services/keyspaces/driver"
)

// TestRestoreTableDefaultTimestampUsesClock: RestoreTable without a
// restoreTimestamp restores to now on the provider clock, as in AWS.
func TestRestoreTableDefaultTimestampUsesClock(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	mustKeyspace(t, m, "app")

	if _, err := m.CreateTable(ctx, ksdriver.CreateTableConfig{
		KeyspaceName: "app", Name: "src", SchemaDefinition: sampleSchema(),
	}); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	restored, err := m.RestoreTable(ctx, ksdriver.RestoreTableConfig{
		SourceKeyspace: "app", SourceTable: "src", TargetKeyspace: "app", TargetTable: "dst",
	})
	if err != nil {
		t.Fatalf("RestoreTable without restoreTimestamp: %v", err)
	}

	if !restored.CreationTimestamp.Equal(m.opts.Clock.Now()) {
		t.Fatalf("CreationTimestamp = %v, want %v", restored.CreationTimestamp, m.opts.Clock.Now())
	}
}
