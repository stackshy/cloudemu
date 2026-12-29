package logging

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/ociwork"
	"github.com/stackshy/cloudemu/v2/services/logging/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// TestLoggingOperations: each call names its log or log group and its action.
func TestLoggingOperations(t *testing.T) {
	const compartment = "ocid1.compartment.oc1..a"

	m := New(config.NewOptions())
	ctx := t.Context()
	g := &driver.OCILogGroup{ID: "ocid1.loggroup.oc1.iad.g", CompartmentID: compartment}
	l := &driver.OCILog{ID: "ocid1.log.oc1.iad.l", CompartmentID: compartment}

	for _, tc := range []struct {
		typ, entity, action string
		describe            func() (opdriver.Start, bool)
	}{
		{"CREATE_LOG_GROUP", "loggroup", ociwork.Created, func() (opdriver.Start, bool) {
			return m.createGroupOperation(ctx, driver.OCILogGroupSpec{}, g)
		}},
		{"UPDATE_LOG_GROUP", "loggroup", ociwork.Updated, func() (opdriver.Start, bool) {
			return m.updateGroupOperation(ctx, g.ID, driver.OCILogGroupUpdate{}, g)
		}},
		{"DELETE_LOG_GROUP", "loggroup", ociwork.Deleted, func() (opdriver.Start, bool) { return m.deleteGroupOperation(ctx, g.ID, g) }},
		{"MOVE_LOG_GROUP", "loggroup", ociwork.Updated, func() (opdriver.Start, bool) {
			return m.moveGroupOperation(ctx, g.ID, compartment)
		}},
		{"CREATE_LOG", "log", ociwork.Created, func() (opdriver.Start, bool) {
			return m.createLogOperation(ctx, g.ID, driver.OCILogSpec{}, l)
		}},
		{"UPDATE_LOG", "log", ociwork.Updated, func() (opdriver.Start, bool) {
			return m.updateLogOperation(ctx, g.ID, l.ID, driver.OCILogUpdate{}, l)
		}},
		{"DELETE_LOG", "log", ociwork.Deleted, func() (opdriver.Start, bool) { return m.deleteLogOperation(ctx, g.ID, l.ID, l) }},
		{"MOVE_LOG", "log", ociwork.Updated, func() (opdriver.Start, bool) { return m.moveLogOperation(ctx, g.ID, l.ID, g.ID, l) }},
	} {
		t.Run(tc.typ, func(t *testing.T) {
			got, ok := tc.describe()
			assert.True(t, ok)
			assert.Equal(t, tc.typ, got.Type)
			assert.Equal(t, compartment, got.Parent)
			assert.Equal(t, tc.entity, got.Resources[0].Type)
			assert.Equal(t, tc.action, got.Resources[0].Action)
		})
	}
}
