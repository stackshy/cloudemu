package firestore

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

func TestNestedArrayIsRefused(t *testing.T) {
	ctx := context.Background()
	m := New(nil)
	nested := []any{[]any{1}}
	inMap := []any{map[string]any{"a": []any{[]any{1}}}}

	for name, v := range map[string]any{"direct": nested, "inside a map": inMap} {
		if err := checkArrays(v); !cerrors.IsInvalidArgument(err) {
			t.Errorf("%s: %v, want InvalidArgument", name, err)
		}
	}

	// An array in a map in an array is a value Firestore takes.
	if err := checkArrays([]any{map[string]any{"a": []any{1}}}); err != nil {
		t.Errorf("array in a map in an array: %v", err)
	}

	if err := checkWriteArrays([]driver.FirestoreWrite{
		{Transforms: []driver.FirestoreTransform{{Elements: nested}}},
	}); !cerrors.IsInvalidArgument(err) {
		t.Errorf("array union of arrays: %v, want InvalidArgument", err)
	}

	err := checkQueryArrays(&driver.FirestoreQuery{Where: &driver.FirestoreFilter{
		Filters: []driver.FirestoreFilter{{Op: "IN", Value: nested}},
	}})
	if !cerrors.IsInvalidArgument(err) {
		t.Errorf("IN of arrays: %v, want InvalidArgument", err)
	}

	// The array is refused before the database is looked up.
	_, err = m.PartitionQuery(ctx, driver.FirestoreQuery{
		Project: "p", Database: "none", Where: &driver.FirestoreFilter{Op: "EQUAL", Value: nested},
	}, 1)
	if !cerrors.IsInvalidArgument(err) {
		t.Errorf("PartitionQuery: %v, want InvalidArgument", err)
	}

	if err := m.CreateTable(ctx, driver.TableConfig{Name: "c", PartitionKey: "id"}); err != nil {
		t.Fatal(err)
	}

	if err := m.PutItem(ctx, "c", map[string]any{"id": "1", "a": nested}); !cerrors.IsInvalidArgument(err) {
		t.Errorf("PutItem: %v, want InvalidArgument", err)
	}
}
