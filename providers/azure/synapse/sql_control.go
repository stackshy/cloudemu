package synapse

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/synapse/driver"
)

// SetSQLControl sets whether the workspace's managed identity may control its
// SQL pools.
func (m *Mock) SetSQLControl(_ context.Context, ws driver.WorkspaceRef, desired driver.SQLControlState) (*driver.SQLControl, error) {
	enabled := strings.EqualFold(string(desired), string(driver.SQLControlEnabled))
	if !enabled && !strings.EqualFold(string(desired), string(driver.SQLControlDisabled)) {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "desiredState must be %s or %s, not %q",
			driver.SQLControlEnabled, driver.SQLControlDisabled, desired)
	}

	var out *driver.SQLControl

	found := m.workspaces.Update(workspaceKey(ws), func(d *workspaceData) *workspaceData {
		d.SQLControlEnabled = enabled
		out = d.sqlControl()

		return d
	})
	if !found {
		return nil, parentNotFound(ws.Name)
	}

	return out, nil
}

// GetSQLControl returns the managed identity SQL control setting.
func (m *Mock) GetSQLControl(_ context.Context, ws driver.WorkspaceRef) (*driver.SQLControl, error) {
	d, ok := m.workspaces.Get(workspaceKey(ws))
	if !ok {
		return nil, parentNotFound(ws.Name)
	}

	return d.sqlControl(), nil
}

// sqlControl is the setting as Azure reports it once a change is done: the
// actual state is the desired one.
func (d *workspaceData) sqlControl() *driver.SQLControl {
	state := driver.SQLControlDisabled
	if d.SQLControlEnabled {
		state = driver.SQLControlEnabled
	}

	return &driver.SQLControl{
		ID:           d.Workspace.ID + "/managedIdentitySqlControlSettings/default",
		DesiredState: state, ActualState: state,
	}
}
