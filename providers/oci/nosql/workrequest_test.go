package nosql

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/ociwork"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// TestTableOperations: NoSQL has three operation types, so a compartment move
// reports as UPDATE_TABLE.
func TestTableOperations(t *testing.T) {
	m := New(config.NewOptions())
	ctx := t.Context()
	table := &driver.OCITable{ID: "ocid1.nosqltable.oc1.iad.t", CompartmentID: "ocid1.compartment.oc1..a"}

	for _, tc := range []struct {
		name, typ, action string
		describe          func() (opdriver.Start, bool)
	}{
		{"create", "CREATE_TABLE", ociwork.Created, func() (opdriver.Start, bool) {
			return m.createOCITableOperation(ctx, driver.OCITableSpec{}, table)
		}},
		{"update", "UPDATE_TABLE", ociwork.Updated, func() (opdriver.Start, bool) {
			return m.updateOCITableOperation(ctx, "", table.ID, driver.OCITableUpdate{}, table)
		}},
		{"move", "UPDATE_TABLE", ociwork.Updated, func() (opdriver.Start, bool) {
			return m.changeOCITableCompartmentOperation(ctx, "", table.ID, "", table)
		}},
		{"delete", "DELETE_TABLE", ociwork.Deleted, func() (opdriver.Start, bool) {
			return m.deleteOCITableOperation(ctx, "", table.ID, false, table)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := tc.describe()
			assert.True(t, ok)
			assert.Equal(t, tc.typ, got.Type)
			assert.Equal(t, table.CompartmentID, got.Parent)
			assert.Equal(t, []opdriver.Resource{{Type: "table", ID: table.ID, Action: tc.action}}, got.Resources)
		})
	}

	_, ok := m.createOCIIndexOperation(ctx, "", "missing", driver.OCIIndexSpec{}, false, nil)
	assert.False(t, ok, "no work request for an index of a table that is gone")
}
