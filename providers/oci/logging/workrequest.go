package logging

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/ociwork"
	"github.com/stackshy/cloudemu/v2/services/logging/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// The describe functions of the methods marked //cloudemu:operation.

func (m *Mock) createGroupOperation(_ context.Context, _ driver.OCILogGroupSpec, out *driver.OCILogGroup) (opdriver.Start, bool) {
	return m.groupWork("CREATE_LOG_GROUP", ociwork.Created, out.CompartmentID, out.ID), true
}

func (m *Mock) updateGroupOperation(
	_ context.Context, _ string, _ driver.OCILogGroupUpdate, out *driver.OCILogGroup,
) (opdriver.Start, bool) {
	return m.groupWork("UPDATE_LOG_GROUP", ociwork.Updated, out.CompartmentID, out.ID), true
}

func (m *Mock) deleteGroupOperation(_ context.Context, _ string, out *driver.OCILogGroup) (opdriver.Start, bool) {
	return m.groupWork("DELETE_LOG_GROUP", ociwork.Deleted, out.CompartmentID, out.ID), true
}

func (m *Mock) moveGroupOperation(_ context.Context, id, compartmentID string) (opdriver.Start, bool) {
	return m.groupWork("MOVE_LOG_GROUP", ociwork.Updated, compartmentID, id), true
}

func (m *Mock) createLogOperation(_ context.Context, _ string, _ driver.OCILogSpec, out *driver.OCILog) (opdriver.Start, bool) {
	return m.logWork("CREATE_LOG", ociwork.Created, out), true
}

func (m *Mock) updateLogOperation(_ context.Context, _, _ string, _ driver.OCILogUpdate, out *driver.OCILog) (opdriver.Start, bool) {
	return m.logWork("UPDATE_LOG", ociwork.Updated, out), true
}

func (m *Mock) deleteLogOperation(_ context.Context, _, _ string, out *driver.OCILog) (opdriver.Start, bool) {
	return m.logWork("DELETE_LOG", ociwork.Deleted, out), true
}

func (m *Mock) moveLogOperation(_ context.Context, _, _, _ string, out *driver.OCILog) (opdriver.Start, bool) {
	return m.logWork("MOVE_LOG", ociwork.Updated, out), true
}

func (m *Mock) groupWork(operation, action, compartmentID, id string) opdriver.Start {
	return ociwork.Request(m.opts, "logging", compartmentID, operation,
		opdriver.Resource{Type: typeLogGroup, ID: id, Action: action})
}

func (m *Mock) logWork(operation, action string, l *driver.OCILog) opdriver.Start {
	return ociwork.Request(m.opts, "logging", l.CompartmentID, operation,
		opdriver.Resource{Type: typeLog, ID: l.ID, Action: action})
}
