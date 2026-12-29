package bigquery

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/bigquery/driver"
)

// ordersSchema is the schema from the bug report: id STRING REQUIRED,
// total NUMERIC.
func ordersSchema() []driver.Field {
	return []driver.Field{
		{Name: "id", Type: "STRING", Mode: "REQUIRED"},
		{Name: "total", Type: "NUMERIC"},
	}
}

func newOrdersTable(t *testing.T) *Mock {
	t.Helper()

	m := newMock(t)
	ctx := t.Context()

	_, err := m.InsertDataset(ctx, testProject, &driver.Dataset{DatasetID: "shop"})
	requireNoError(t, err)

	_, err = m.InsertTable(ctx, testProject, "shop", &driver.Table{TableID: "orders", Schema: ordersSchema()})
	requireNoError(t, err)

	return m
}

func requireInvalidArgument(t *testing.T, err error) {
	t.Helper()

	if cerrors.GetCode(err) != cerrors.InvalidArgument {
		t.Fatalf("want InvalidArgument, got %v", err)
	}
}

// TestInsertTableRejectsUnknownFieldType covers tables.insert accepting a
// field type that does not exist, such as NOPE.
func TestInsertTableRejectsUnknownFieldType(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()

	_, err := m.InsertDataset(ctx, testProject, &driver.Dataset{DatasetID: "shop"})
	requireNoError(t, err)

	for _, schema := range [][]driver.Field{
		{{Name: "x", Type: "NOPE"}},
		{{Name: "addr", Type: "RECORD", Fields: []driver.Field{{Name: "zip", Type: "NOPE"}}}},
		{{Name: "x", Type: "STRING", Mode: "SOMETIMES"}},
		{{Name: "x", Type: "STRING"}, {Name: "X", Type: "INT64"}},
	} {
		_, err = m.InsertTable(ctx, testProject, "shop", &driver.Table{TableID: "t", Schema: schema})
		requireInvalidArgument(t, err)
	}

	// A REQUIRED column is fine at creation time.
	_, err = m.InsertTable(ctx, testProject, "shop", &driver.Table{TableID: "orders", Schema: ordersSchema()})
	requireNoError(t, err)

	// FOREIGN names a column of an external table, so it is a real type.
	_, err = m.InsertTable(ctx, testProject, "shop", &driver.Table{
		TableID: "external",
		Schema:  []driver.Field{{Name: "ext", Type: "FOREIGN"}},
	})
	requireNoError(t, err)
}

// TestPatchTableRejectsRefusedSchemaChanges covers the schema changes
// BigQuery refuses through tables.patch / tables.update.
func TestPatchTableRejectsRefusedSchemaChanges(t *testing.T) {
	m := newOrdersTable(t)
	ctx := t.Context()

	refused := map[string][]driver.Field{
		"add REQUIRED column": append(ordersSchema(),
			driver.Field{Name: "must", Type: "STRING", Mode: "REQUIRED"}),
		"change column type": {
			{Name: "id", Type: "INT64", Mode: "REQUIRED"},
			{Name: "total", Type: "NUMERIC"},
		},
		"tighten NULLABLE to REQUIRED": {
			{Name: "id", Type: "STRING", Mode: "REQUIRED"},
			{Name: "total", Type: "NUMERIC", Mode: "REQUIRED"},
		},
		"drop a column": {
			{Name: "id", Type: "STRING", Mode: "REQUIRED"},
		},
		"unknown type on a new column": append(ordersSchema(),
			driver.Field{Name: "x", Type: "NOPE"}),
	}

	edits := []func(context.Context, string, string, string, *driver.TablePatch) (*driver.Table, error){
		m.PatchTable, m.UpdateTable,
	}

	for name, schema := range refused {
		for _, edit := range edits {
			_, err := edit(ctx, testProject, "shop", "orders", &driver.TablePatch{SchemaSet: true, Schema: schema})
			if cerrors.GetCode(err) != cerrors.InvalidArgument {
				t.Errorf("%s: want InvalidArgument, got %v", name, err)
			}
		}
	}

	// A refused change leaves the stored schema untouched.
	got, err := m.GetTable(ctx, testProject, "shop", "orders")
	requireNoError(t, err)

	if len(got.Schema) != 2 || got.Schema[0].Type != "STRING" || got.Schema[0].Mode != "REQUIRED" {
		t.Fatalf("schema changed by a refused patch: %+v", got.Schema)
	}
}

// TestPatchTableAllowsSchemaChanges covers the schema changes BigQuery
// allows: adding a NULLABLE column and relaxing REQUIRED to NULLABLE.
func TestPatchTableAllowsSchemaChanges(t *testing.T) {
	m := newOrdersTable(t)
	ctx := t.Context()

	updated := []driver.Field{
		{Name: "id", Type: "STRING", Mode: "NULLABLE"}, // relaxed from REQUIRED
		{Name: "total", Type: "NUMERIC"},
		{Name: "note", Type: "STRING"}, // added NULLABLE
		{Name: "tags", Type: "STRING", Mode: "REPEATED"},
	}

	patched, err := m.PatchTable(ctx, testProject, "shop", "orders",
		&driver.TablePatch{SchemaSet: true, Schema: updated})
	requireNoError(t, err)

	if len(patched.Schema) != 4 || patched.Schema[0].Mode != "NULLABLE" {
		t.Fatalf("allowed schema change not applied: %+v", patched.Schema)
	}
}

// TestPatchTableNestedSchemaChange checks the same rules inside a RECORD:
// a nested REQUIRED field may not be added, and a nested type may not change.
func TestPatchTableNestedSchemaChange(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()

	_, err := m.InsertDataset(ctx, testProject, &driver.Dataset{DatasetID: "shop"})
	requireNoError(t, err)

	schema := []driver.Field{
		{Name: "addr", Type: "RECORD", Fields: []driver.Field{{Name: "zip", Type: "STRING"}}},
		{Name: "n", Type: "INTEGER"},
	}

	_, err = m.InsertTable(ctx, testProject, "shop", &driver.Table{TableID: "t", Schema: schema})
	requireNoError(t, err)

	addRequired := []driver.Field{
		{Name: "addr", Type: "RECORD", Fields: []driver.Field{
			{Name: "zip", Type: "STRING"},
			{Name: "city", Type: "STRING", Mode: "REQUIRED"},
		}},
		{Name: "n", Type: "INTEGER"},
	}

	_, err = m.PatchTable(ctx, testProject, "shop", "t", &driver.TablePatch{SchemaSet: true, Schema: addRequired})
	requireInvalidArgument(t, err)

	// The STRUCT spelling of RECORD and the INT64 spelling of INTEGER name
	// the same types, so restating a schema with them is not a type change.
	restated := []driver.Field{
		{Name: "addr", Type: "STRUCT", Fields: []driver.Field{{Name: "zip", Type: "STRING"}}},
		{Name: "n", Type: "INT64"},
	}

	_, err = m.PatchTable(ctx, testProject, "shop", "t", &driver.TablePatch{SchemaSet: true, Schema: restated})
	requireNoError(t, err)

	// A nested type may not change either.
	nestedTypeChange := []driver.Field{
		{Name: "addr", Type: "RECORD", Fields: []driver.Field{{Name: "zip", Type: "INT64"}}},
		{Name: "n", Type: "INT64"},
	}

	_, err = m.PatchTable(ctx, testProject, "shop", "t", &driver.TablePatch{SchemaSet: true, Schema: nestedTypeChange})
	requireInvalidArgument(t, err)
}

// TestPatchTableFirstSchema checks a table created without a schema: its
// first schema may carry REQUIRED columns, as at creation time, including
// after a PUT without a schema cleared the columns.
func TestPatchTableFirstSchema(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()

	_, err := m.InsertDataset(ctx, testProject, &driver.Dataset{DatasetID: "shop"})
	requireNoError(t, err)

	_, err = m.InsertTable(ctx, testProject, "shop", &driver.Table{TableID: "bare"})
	requireNoError(t, err)

	_, err = m.PatchTable(ctx, testProject, "shop", "bare",
		&driver.TablePatch{SchemaSet: true, Schema: ordersSchema()})
	requireNoError(t, err)

	// A PUT without a schema clears the columns; sending the full schema
	// again is a first schema again, not adding REQUIRED columns.
	_, err = m.UpdateTable(ctx, testProject, "shop", "bare", &driver.TablePatch{})
	requireNoError(t, err)

	_, err = m.UpdateTable(ctx, testProject, "shop", "bare",
		&driver.TablePatch{SchemaSet: true, Schema: ordersSchema()})
	requireNoError(t, err)
}
