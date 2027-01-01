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
		if err := checkArrays(v); cerrors.ReasonOf(err) != driver.FirestoreReasonNestedArray {
			t.Errorf("%s: %v, want reason %s", name, err, driver.FirestoreReasonNestedArray)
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

	// IN and NOT_IN compare whole field values, so a candidate may be an array.
	for _, tt := range []struct {
		op      string
		value   any
		refused bool
	}{
		{op: "IN", value: nested},
		{op: "NOT_IN", value: nested},
		{op: "IN", value: []any{nested}, refused: true},
		{op: "ARRAY_CONTAINS_ANY", value: nested, refused: true},
	} {
		err := checkQueryArrays(&driver.FirestoreQuery{Where: &driver.FirestoreFilter{
			Filters: []driver.FirestoreFilter{{Op: tt.op, Value: tt.value}},
		}})
		if cerrors.IsInvalidArgument(err) != tt.refused {
			t.Errorf("%s %v: %v, want refused %v", tt.op, tt.value, err, tt.refused)
		}
	}

	// The array is refused before the database is looked up.
	_, err := m.PartitionQuery(ctx, driver.FirestoreQuery{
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
