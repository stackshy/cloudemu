package firestore

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/firestorevalue"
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

// TestRulesHoldWithoutTheHandler checks that a Go caller meets the rules a
// request does.
func TestRulesHoldWithoutTheHandler(t *testing.T) {
	ctx := t.Context()
	m := New(config.NewOptions())

	if err := m.CreateTable(ctx, driver.TableConfig{Name: "c", PartitionKey: "id"}); err != nil {
		t.Fatal(err)
	}

	for name, item := range map[string]map[string]any{
		"reserved":  {"id": "1", "__bad__": 1},
		"empty":     {"id": "1", "": 1},
		"geo point": {"id": "1", "at": firestorevalue.GeoPoint{Latitude: 91}},
	} {
		if err := m.PutItem(ctx, "c", item); !cerrors.IsInvalidArgument(err) {
			t.Errorf("PutItem %s: %v, want InvalidArgument", name, err)
		}
	}

	negative, zero := int64(-1), int64(0)

	for name, aggregations := range map[string][]driver.FirestoreAggregation{
		"negative upTo": {{Kind: driver.FirestoreCount, UpTo: &negative}},
		"zero upTo":     {{Kind: driver.FirestoreCount, UpTo: &zero}},
		"alias twice":   {{Alias: "a", Kind: driver.FirestoreCount}, {Alias: "a", Kind: driver.FirestoreCount}},
	} {
		if err := validateAggregations(aggregations); !cerrors.IsInvalidArgument(err) {
			t.Errorf("%s: %v, want InvalidArgument", name, err)
		}
	}

	_, err := m.Commit(ctx, driver.FirestoreCommit{Project: "p", Database: "(default)", Writes: []driver.FirestoreWrite{{
		FirestoreDocument: driver.FirestoreDocument{Collection: "c", ID: "d"},
		Transforms:        []driver.FirestoreTransform{{Path: []string{"n"}, Op: driver.FirestoreIncrement, Operand: "x"}},
	}}})
	if !cerrors.IsInvalidArgument(err) {
		t.Errorf("increment by a string: %v, want InvalidArgument", err)
	}
}

func TestAdminRulesHoldWithoutTheHandler(t *testing.T) {
	ctx := t.Context()
	m := New(config.NewOptions())

	_, err := m.CreateFirestoreIndex(ctx, driver.FirestoreIndex{Project: "p", Database: "nodb", CollectionGroup: "c", Fields: []driver.FirestoreIndexField{
		{FieldPath: "a", Order: "ASCENDING"}, {FieldPath: "b", Order: "ASCENDING"},
	}})
	if !cerrors.IsNotFound(err) {
		t.Errorf("index in a missing database: %v, want NotFound", err)
	}

	_, err = m.UpdateFirestoreField(ctx, driver.FirestoreFieldRef{Project: "p", Database: "nodb", CollectionGroup: "c", FieldPath: "f"},
		driver.FirestoreFieldUpdate{})
	if !cerrors.IsNotFound(err) {
		t.Errorf("field in a missing database: %v, want NotFound", err)
	}

	if _, err = m.CreateFirestoreDatabase(ctx, driver.FirestoreDatabase{Project: "p", DatabaseID: "mydb", LocationID: "nam5"}); err != nil {
		t.Fatal(err)
	}

	// The provider counts the documents itself before it changes a type.
	_, err = m.Commit(ctx, driver.FirestoreCommit{Project: "p", Database: "mydb", Writes: []driver.FirestoreWrite{{
		FirestoreDocument: driver.FirestoreDocument{Collection: "c", ID: "d"}, Fields: map[string]any{"n": 1},
	}}})
	if err != nil {
		t.Fatal(err)
	}

	datastore := "DATASTORE_MODE"

	_, err = m.UpdateFirestoreDatabase(ctx, "p", "mydb", driver.FirestoreDatabaseUpdate{Type: &datastore})
	if !cerrors.IsFailedPrecondition(err) {
		t.Errorf("type change of a database with documents: %v, want FailedPrecondition", err)
	}

	_, err = m.UpdateFirestoreDatabase(ctx, "p", "mydb", driver.FirestoreDatabaseUpdate{Paths: []string{"bogus"}})
	if !cerrors.IsInvalidArgument(err) {
		t.Errorf("unknown mask path: %v, want InvalidArgument", err)
	}
}
