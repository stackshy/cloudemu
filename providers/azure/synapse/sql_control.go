package synapse

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/synapse/driver"
)

// SetSQLControl sets whether the workspace's managed identity may control its
// SQL pools. The actual state follows the desired one at once.
func (m *Mock) SetSQLControl(_ context.Context, ws driver.WorkspaceRef, desired driver.SettingState) (*driver.SQLControl, error) {
	desired, err := settingState("desiredState", desired)
	if err != nil {
		return nil, err
	}

	var out *driver.SQLControl

	found := m.workspaces.Update(workspaceKey(ws), func(d *workspaceData) *workspaceData {
		d.SQLControl = desired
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

func (d *workspaceData) sqlControl() *driver.SQLControl {
	return &driver.SQLControl{
		ID:           d.Workspace.ID + "/managedIdentitySqlControlSettings/default",
		DesiredState: d.SQLControl, ActualState: d.SQLControl,
	}
}

// settingState returns state in Azure's spelling. field names it in the error
// for anything but enabled or disabled.
func settingState(field string, state driver.SettingState) (driver.SettingState, error) {
	for _, known := range []driver.SettingState{driver.SettingEnabled, driver.SettingDisabled} {
		if strings.EqualFold(string(state), string(known)) {
			return known, nil
		}
	}

	return "", cerrors.Newf(cerrors.InvalidArgument, "%s must be %s or %s, not %q",
		field, driver.SettingEnabled, driver.SettingDisabled, state)
}
