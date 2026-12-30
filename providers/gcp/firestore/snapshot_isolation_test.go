package firestore

import (
	"errors"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

// TestFrozenViewIsolatedFromWrites: writes after a snapshot is frozen do not
// change what it encodes to, and need not wait for the encoding.
func TestFrozenViewIsolatedFromWrites(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()

	if err := errors.Join(
		m.CreateTable(ctx, driver.TableConfig{Name: "t", PartitionKey: "id"}),
		m.UpdateStreamConfig(ctx, "t", driver.StreamConfig{Enabled: true, ViewType: "NEW_AND_OLD_IMAGES"}),
		m.PutItem(ctx, "t", map[string]any{"id": "a", "nested": map[string]any{"n": "1"}}),
		m.TagResource(ctx, "t", map[string]string{"env": "before"}),
	); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CreateIndex(ctx, "t", driver.GSIConfig{Name: "first", PartitionKey: "x"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CreateIndex(ctx, "t", driver.GSIConfig{Name: "second", PartitionKey: "y"}); err != nil {
		t.Fatal(err)
	}

	err := snapshottest.Isolated(ctx, m, func() error {
		_, updateErr := m.UpdateItem(ctx, driver.UpdateItemInput{
			Table: "t", Key: map[string]any{"id": "a"},
			Actions: []driver.UpdateAction{{Action: "SET", Field: "nested", Value: map[string]any{"n": "2"}}},
		})

		return errors.Join(
			updateErr,
			m.PutItem(ctx, "t", map[string]any{"id": "b"}),
			m.TagResource(ctx, "t", map[string]string{"env": "after"}),
			m.UpdateTTL(ctx, "t", driver.TTLConfig{Enabled: true, AttributeName: "ttl"}),
			m.DeleteIndex(ctx, "t", "first"),
		)
	})
	if err != nil {
		t.Fatal(err)
	}
}
