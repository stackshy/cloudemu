package nosql_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

// The library refuses what the API refuses, with the same message.
func TestInvalidInput(t *testing.T) {
	m, _ := newMock(t)
	ctx := t.Context()
	limits := driver.OCITableLimits{MaxReadUnits: 1, MaxWriteUnits: 1, MaxStorageInGBs: 1}

	list := func(f driver.OCITableFilter) error { return errOf(m.FindOCITables(ctx, f)) }
	_, _, noStatement := m.QueryOCI(ctx, "c", "", "", 1)

	for _, tt := range []struct {
		name string
		err  error
		want string
	}{
		{"table without a compartment", errOf(m.CreateOCITable(ctx, driver.OCITableSpec{Name: "a", Limits: limits})),
			"compartmentId is required"},
		{"table without limits", errOf(m.CreateOCITable(ctx, driver.OCITableSpec{Name: "a", CompartmentID: "c"})), "tableLimits is required"},
		{"table without a name", errOf(m.CreateOCITable(ctx, driver.OCITableSpec{CompartmentID: "c", Limits: limits})), "name is required"},
		{"tables by an unknown key", list(driver.OCITableFilter{SortBy: "size"}), "sortBy size is not timeCreated or name"},
		{"tables in an unknown order", list(driver.OCITableFilter{SortOrder: "UP"}), "sortOrder UP is not ASC or DESC"},
		{"tables in an unknown state", list(driver.OCITableFilter{LifecycleState: "GONE"}),
			"lifecycleState GONE is not one of ALL, CREATING, UPDATING, ACTIVE, DELETING, DELETED, FAILED, INACTIVE"},
		{"move of a table to nowhere", errOf(m.ChangeOCITableCompartment(ctx, "c", "t", "")), "toCompartmentId is required"},
		{"index on a JSON path", errOf(m.CreateOCIIndex(ctx, "c", "t", driver.OCIIndexSpec{Name: "i", JSONKeys: true}, false)),
			"JSON-path index keys (jsonPath, jsonFieldType) are not supported; CloudEmu indexes declared columns"},
		{"query without a statement", noStatement, "statement is required"},
		{"row without a value", errOf(m.PutOCIRow(ctx, "c", "t", nil, driver.OCIWriteOptions{})), "value is required"},
		{"row without a key", errOf(m.GetOCIRow(ctx, "c", "t", nil)), "at least one key parameter is required"},
		{"delete of a row without a key", errOf(m.DeleteOCIRow(ctx, "c", "t", nil)), "at least one key parameter is required"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(tt.err))
			assert.Equal(t, tt.want, cerrors.Message(tt.err))
		})
	}
}

// An OCID names a table across the tenancy, but a caller that names another
// compartment does not see it.
func TestTableOfAnotherCompartment(t *testing.T) {
	m, _ := newMock(t)
	ctx := t.Context()

	table, err := m.CreateOCITable(ctx, driver.OCITableSpec{
		Name: "t", CompartmentID: "c", DDLStatement: "CREATE TABLE t (id INTEGER, PRIMARY KEY(id))",
		Limits: driver.OCITableLimits{MaxReadUnits: 1, MaxWriteUnits: 1, MaxStorageInGBs: 1},
	})
	require.NoError(t, err)

	_, err = m.GetOCITable(ctx, "", table.ID)
	require.NoError(t, err)

	_, err = m.GetOCITable(ctx, "other", table.ID)
	assert.True(t, cerrors.IsNotFound(err))
	assert.Equal(t, `table "`+table.ID+`" not found`, cerrors.Message(err))
}
