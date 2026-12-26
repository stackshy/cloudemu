package synapse

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/synapse/driver"
)

func assertPoolSettings(t *testing.T, m *Mock, what string, encryption, geoBackup driver.SettingState) {
	t.Helper()

	p, err := m.GetSQLPool(context.Background(), wsRef(), "dw")
	requireNoError(t, err)
	assertEqual(t, what, [2]driver.SettingState{p.Encryption, p.GeoBackup}, [2]driver.SettingState{encryption, geoBackup})
}

func TestSQLPoolSettings(t *testing.T) {
	ctx := context.Background()
	m := newWithWorkspace(t)

	_, err := m.CreateOrUpdateSQLPool(ctx, wsRef(), "dw", &driver.SQLPoolInput{Location: "eastus"})
	requireNoError(t, err)
	assertPoolSettings(t, m, "new pool", driver.SettingDisabled, driver.SettingEnabled)

	p, err := m.SetSQLPoolEncryption(ctx, wsRef(), "DW", "enabled")
	requireNoError(t, err)
	assertEqual(t, "encryption of the reply", p.Encryption, driver.SettingEnabled)

	p, err = m.SetSQLPoolGeoBackup(ctx, wsRef(), "dw", driver.SettingDisabled)
	requireNoError(t, err)
	assertEqual(t, "geo backup of the reply", p.GeoBackup, driver.SettingDisabled)

	_, err = m.CreateOrUpdateSQLPool(ctx, wsRef(), "dw", &driver.SQLPoolInput{Location: "eastus", Collation: "x"})
	requireNoError(t, err)
	assertPoolSettings(t, m, "after a replace", driver.SettingEnabled, driver.SettingDisabled)

	seg, err := snapshottest.Take(ctx, m, snapshot.Options{})
	requireNoError(t, err)

	restored := New()
	requireNoError(t, restored.Restore(ctx, seg))
	assertPoolSettings(t, restored, "after a restore", driver.SettingEnabled, driver.SettingDisabled)
}

func TestSQLPoolSettingErrors(t *testing.T) {
	ctx := context.Background()
	m := newWithWorkspace(t)

	_, err := m.CreateOrUpdateSQLPool(ctx, wsRef(), "dw", &driver.SQLPoolInput{Location: "eastus"})
	requireNoError(t, err)

	noWorkspace := wsRef()
	noWorkspace.Name = "none"

	for name, set := range map[string]func(context.Context, driver.WorkspaceRef, string, driver.SettingState) (*driver.SQLPool, error){
		"encryption": m.SetSQLPoolEncryption, "geo backup": m.SetSQLPoolGeoBackup,
	} {
		_, err := set(ctx, wsRef(), "dw", "Paused")
		if !cerrors.IsInvalidArgument(err) {
			t.Errorf("%s: unknown state: error %v, want InvalidArgument", name, err)
		}

		_, err = set(ctx, wsRef(), "none", driver.SettingEnabled)
		assertNotFound(t, name+" of a missing pool", err, "", "SQL pool not found: none")

		_, err = set(ctx, noWorkspace, "dw", driver.SettingEnabled)
		assertNotFound(t, name+" in a missing workspace", err, driver.ReasonParentNotFound, "workspace not found: none")
	}

	assertPoolSettings(t, m, "after the refusals", driver.SettingDisabled, driver.SettingEnabled)
}
