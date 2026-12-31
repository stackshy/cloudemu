package databricks

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

// workspaceIn creates a workspace in a region and returns its id.
func workspaceIn(t *testing.T, m *Mock, name, location string) string {
	t.Helper()

	cfg := validConfig()
	cfg.Name, cfg.Location = name, location

	ws, err := m.CreateWorkspace(context.Background(), cfg)
	requireNoError(t, err)

	return ws.WorkspaceID
}

func currentMetastore(t *testing.T, m *Mock, ws string) string {
	t.Helper()

	a, err := m.CurrentMetastore(context.Background(), ws)
	requireNoError(t, err)
	assertEqual(t, ws, a.WorkspaceID)

	return a.MetastoreID
}

func assertUnassigned(t *testing.T, err error) {
	t.Helper()

	assertEqual(t, true, errors.IsNotFound(err))
	assertEqual(t, driver.ReasonMetastoreDoesNotExist, errors.ReasonOf(err))
}

func TestMetastorePerRegion(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	made, err := m.CreateMetastore(ctx, "", driver.MetastoreConfig{Name: "mine", Region: "West US 2"})
	requireNoError(t, err)
	assertEqual(t, "westus2", made.Region)

	west := workspaceIn(t, m, "west", "westus2")
	assertEqual(t, made.ID, currentMetastore(t, m, west))

	one, two := workspaceIn(t, m, "one", "northeurope"), workspaceIn(t, m, "two", "North Europe")
	assertEqual(t, currentMetastore(t, m, one), currentMetastore(t, m, two))
	assertEqual(t, false, currentMetastore(t, m, one) == made.ID)

	all, err := m.ListMetastores(ctx, one)
	requireNoError(t, err)
	assertEqual(t, 2, len(all))

	ms, err := m.MetastoreSummary(ctx, two)
	requireNoError(t, err)
	assertEqual(t, "metastore_azure_northeurope", ms.Name)

	// A region has one metastore; without a region it is the workspace's.
	_, err = m.CreateMetastore(ctx, one, driver.MetastoreConfig{Name: "second"})
	assertEqual(t, true, errors.IsFailedPrecondition(err))

	_, err = m.CreateMetastore(ctx, one, driver.MetastoreConfig{Name: "mine", Region: "uksouth"})
	assertEqual(t, true, errors.IsAlreadyExists(err))
}

func TestDefaultWorkspaceJoinsRegionalMetastore(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	all, err := m.ListMetastores(ctx, "")
	requireNoError(t, err)
	assertEqual(t, 0, len(all))

	_, err = m.CreateCatalog(ctx, "", driver.CatalogConfig{Name: "c"})
	requireNoError(t, err)

	ms, err := m.MetastoreSummary(ctx, "")
	requireNoError(t, err)
	assertEqual(t, regionName(m.opts.Region), ms.Region)

	// Once unassigned it stays so.
	requireNoError(t, m.UnassignMetastore(ctx, "", string(defaultWorkspace()), ms.ID))

	_, err = m.ListCatalogs(ctx, "")
	assertUnassigned(t, err)
}

func TestMetastoreAssignment(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	one, two := workspaceIn(t, m, "one", "eastus"), workspaceIn(t, m, "two", "eastus")
	other := workspaceIn(t, m, "other", "westus2")
	east, west := currentMetastore(t, m, one), currentMetastore(t, m, other)

	_, err := m.CreateCatalog(ctx, one, driver.CatalogConfig{Name: "c"})
	requireNoError(t, err)

	assertUnassigned(t, m.UnassignMetastore(ctx, one, two, west))
	requireNoError(t, m.UnassignMetastore(ctx, one, two, east))

	_, err = m.GetCatalog(ctx, two, "c")
	assertUnassigned(t, err)
	assertUnassigned(t, m.UnassignMetastore(ctx, one, two, east))

	tests := []struct {
		name   string
		assign driver.MetastoreAssignment
		code   errors.Code
	}{
		{"unknown workspace", driver.MetastoreAssignment{WorkspaceID: "1", MetastoreID: east}, errors.NotFound},
		{"unknown metastore", driver.MetastoreAssignment{WorkspaceID: two, MetastoreID: "x"}, errors.NotFound},
		{"no metastore", driver.MetastoreAssignment{WorkspaceID: two}, errors.NotFound},
		{"other region", driver.MetastoreAssignment{WorkspaceID: two, MetastoreID: west}, errors.InvalidArgument},
		{"no workspace", driver.MetastoreAssignment{MetastoreID: east}, errors.InvalidArgument},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assertEqual(t, tc.code, errors.GetCode(m.AssignMetastore(ctx, one, tc.assign)))
		})
	}

	requireNoError(t, m.AssignMetastore(ctx, one, driver.MetastoreAssignment{WorkspaceID: two, MetastoreID: east, DefaultCatalogName: "c"}))
	requireNoError(t, m.AssignMetastore(ctx, one, driver.MetastoreAssignment{WorkspaceID: two}))

	a, err := m.CurrentMetastore(ctx, two)
	requireNoError(t, err)
	assertEqual(t, driver.MetastoreAssignment{WorkspaceID: two, MetastoreID: east, DefaultCatalogName: "c"}, *a)

	_, err = m.GetCatalog(ctx, two, "c")
	requireNoError(t, err)
}

func TestDeleteMetastoreForce(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	ws := workspaceIn(t, m, "one", "eastus")
	id := currentMetastore(t, m, ws)

	_, err := m.CreateCatalog(ctx, ws, driver.CatalogConfig{Name: "c"})
	requireNoError(t, err)

	assertEqual(t, true, errors.IsFailedPrecondition(m.DeleteMetastore(ctx, ws, id, false)))
	requireNoError(t, m.DeleteMetastore(ctx, ws, id, true))
	assertUnassigned(t, m.DeleteMetastore(ctx, ws, id, true))

	_, err = m.GetCatalog(ctx, ws, "c")
	assertUnassigned(t, err)
	assertEqual(t, 0, m.uc.catalogs.Len()+m.uc.schemas.Len())

	// The region is free again, and a workspace is not assigned by itself.
	made, err := m.CreateMetastore(ctx, ws, driver.MetastoreConfig{Name: "new"})
	requireNoError(t, err)

	_, err = m.CurrentMetastore(ctx, ws)
	assertUnassigned(t, err)
	requireNoError(t, m.AssignMetastore(ctx, ws, driver.MetastoreAssignment{WorkspaceID: ws, MetastoreID: made.ID}))

	list, err := m.ListCatalogs(ctx, ws)
	requireNoError(t, err)
	assertEqual(t, 0, len(list))
}

func TestUpdateMetastoreKeepsID(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	ws, other := workspaceIn(t, m, "one", "eastus"), workspaceIn(t, m, "two", "westus2")
	id := currentMetastore(t, m, ws)
	name, owner, taken := "renamed", "admins", "metastore_azure_westus2"

	got, err := m.UpdateMetastore(ctx, ws, id, driver.MetastoreUpdate{NewName: &name, Owner: &owner})
	requireNoError(t, err)
	assertEqual(t, id, got.ID)

	read, err := m.GetMetastore(ctx, other, id)
	requireNoError(t, err)
	assertEqual(t, name, read.Name)
	assertEqual(t, owner, read.Owner)

	_, err = m.UpdateMetastore(ctx, ws, id, driver.MetastoreUpdate{NewName: &taken})
	assertEqual(t, true, errors.IsAlreadyExists(err))

	_, err = m.UpdateMetastore(ctx, ws, "x", driver.MetastoreUpdate{})
	assertUnassigned(t, err)
}

// TestUnityCatalogOutlivesWorkspace deletes the only workspace of a metastore:
// its catalogs stay for the next workspace of the region, and a restore brings
// them back.
func TestUnityCatalogOutlivesWorkspace(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	ws := workspaceIn(t, m, "one", "eastus")
	id := currentMetastore(t, m, ws)

	fillCatalog(t, m, ws)
	requireNoError(t, m.DeleteWorkspace(ctx, validConfig().ResourceGroup, "one"))

	_, err := m.CurrentMetastore(ctx, ws)
	assertEqual(t, true, errors.IsNotFound(err))
	assertEqual(t, 0, m.uc.assignments.Len())

	next := workspaceIn(t, m, "two", "eastus")
	assertEqual(t, id, currentMetastore(t, m, next))

	seg, err := snapshottest.Take(ctx, m, snapshot.Options{})
	requireNoError(t, err)

	restored := newTestMock()
	requireNoError(t, restored.Restore(ctx, seg))
	assertEqual(t, id, currentMetastore(t, restored, next))

	for _, from := range []*Mock{m, restored} {
		_, err = from.GetTable(ctx, next, "c.s.t")
		requireNoError(t, err)

		_, err = from.GetVolume(ctx, next, "c.s.v")
		requireNoError(t, err)

		_, err = from.GetExternalLocation(ctx, next, "l")
		requireNoError(t, err)
	}
}

func TestRestoreBrokenUnityCatalog(t *testing.T) {
	m := newTestMock()

	for _, state := range []string{`{"unityCatalog":[]}`, `{"unityCatalog":{"catalogs":1}}`} {
		if err := m.Restore(context.Background(), snapshot.Segment{State: []byte(state)}); err == nil {
			t.Errorf("restore of %s succeeded", state)
		}
	}
}
