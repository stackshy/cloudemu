package synapse

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/synapse/driver"
)

func assertSQLControl(t *testing.T, m *Mock, what string, state driver.SettingState) {
	t.Helper()

	got, err := m.GetSQLControl(context.Background(), wsRef())
	requireNoError(t, err)
	assertEqual(t, what, *got, driver.SQLControl{
		ID: wsID + "/managedIdentitySqlControlSettings/default", DesiredState: state, ActualState: state,
	})
}

func setSQLControl(t *testing.T, m *Mock, state driver.SettingState) {
	t.Helper()

	got, err := m.SetSQLControl(context.Background(), wsRef(), state)
	requireNoError(t, err)
	assertEqual(t, "states of the reply", [2]driver.SettingState{got.DesiredState, got.ActualState}, [2]driver.SettingState{state, state})
}

func TestSQLControlDefaultsDisabled(t *testing.T) {
	ctx := context.Background()
	m := newWithWorkspace(t)
	assertSQLControl(t, m, "new workspace", driver.SettingDisabled)

	setSQLControl(t, m, driver.SettingEnabled)
	assertSQLControl(t, m, "after enabling", driver.SettingEnabled)

	for _, bad := range []driver.SettingState{"", "Enabling", "Unknown"} {
		if _, err := m.SetSQLControl(ctx, wsRef(), bad); !cerrors.IsInvalidArgument(err) {
			t.Errorf("desired state %q: error %v, want InvalidArgument", bad, err)
		}
	}

	// An update or a replace of the workspace leaves the setting alone.
	_, err := m.UpdateWorkspace(ctx, wsRef(), &driver.WorkspaceInput{Location: "westus"})
	requireNoError(t, err)

	_, _, err = m.CreateOrUpdateWorkspace(ctx, wsRef(), &driver.WorkspaceInput{Location: "westus"})
	requireNoError(t, err)
	assertSQLControl(t, m, "after a replace of the workspace", driver.SettingEnabled)

	setSQLControl(t, m, driver.SettingDisabled)
	assertSQLControl(t, m, "after disabling", driver.SettingDisabled)
}

func TestSQLControlRestored(t *testing.T) {
	ctx := context.Background()
	src := newWithWorkspace(t)
	setSQLControl(t, src, driver.SettingEnabled)

	seg, err := snapshottest.Take(ctx, src, snapshot.Options{})
	requireNoError(t, err)

	dst := New()
	requireNoError(t, dst.Restore(ctx, seg))
	assertSQLControl(t, dst, "restored workspace", driver.SettingEnabled)
}

func TestSQLControlGoneWithWorkspace(t *testing.T) {
	ctx := context.Background()

	for name, remove := range map[string]func(*Mock) error{
		"workspace delete": func(m *Mock) error {
			_, err := m.DeleteWorkspace(ctx, wsRef())
			return err
		},
		"group delete": func(m *Mock) error { return m.Purge(ctx, scope.Scope{Subscription: "sub", ResourceGroup: "rg"}) },
	} {
		t.Run(name, func(t *testing.T) {
			m := newWithWorkspace(t)
			setSQLControl(t, m, driver.SettingEnabled)
			requireNoError(t, remove(m))

			_, err := m.GetSQLControl(ctx, wsRef())
			assertNotFound(t, "get", err, driver.ReasonParentNotFound, "workspace not found: Lake")

			_, err = m.SetSQLControl(ctx, wsRef(), driver.SettingEnabled)
			assertNotFound(t, "set", err, driver.ReasonParentNotFound, "workspace not found: Lake")

			_, _, err = m.CreateOrUpdateWorkspace(ctx, wsRef(), &driver.WorkspaceInput{Location: "eastus"})
			requireNoError(t, err)
			assertSQLControl(t, m, "new workspace of the same name", driver.SettingDisabled)
		})
	}
}
