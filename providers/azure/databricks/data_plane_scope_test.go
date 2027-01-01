package databricks

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func newWorkspace(t *testing.T, m *Mock, name string) *driver.Workspace {
	t.Helper()

	cfg := validConfig()
	cfg.Name = name

	ws, err := m.CreateWorkspace(context.Background(), cfg)
	requireNoError(t, err)

	return ws
}

func TestResolveWorkspace(t *testing.T) {
	m := newTestMock()
	ws := newWorkspace(t, m, "ws-one")
	newWorkspace(t, m, "ws-two")

	tests := []struct {
		name, ref, want string
		missing         bool
	}{
		{name: "host", ref: ws.WorkspaceURL, want: ws.WorkspaceID},
		{name: "ARM id of the header", ref: strings.ToUpper(ws.ID), want: ws.WorkspaceID},
		{name: "default", want: workspaceID("")},
		{name: "unknown host", ref: "adb-1.1.azuredatabricks.net", missing: true},
		{name: "unknown ARM id", ref: ws.ID + "x", missing: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := m.ResolveWorkspace(context.Background(), tc.ref)
			assertEqual(t, tc.missing, errors.IsNotFound(err))
			assertEqual(t, tc.want, got)
		})
	}
}

// fill makes one object of every kind in a workspace.
func fill(t *testing.T, m *Mock, ws string) (clusterID string) {
	t.Helper()

	ctx := context.Background()

	_, err := m.CreateInstancePool(ctx, ws, driver.InstancePoolConfig{Name: "p", NodeTypeID: "nt"})
	requireNoError(t, err)

	cl, err := m.CreateCluster(ctx, ws, driver.ClusterConfig{Name: "c", SparkVersion: "13.3", NodeTypeID: "nt"})
	requireNoError(t, err)
	requireNoError(t, m.InstallLibraries(ctx, ws, cl.ID, []driver.LibrarySpec{{Jar: "a.jar"}}))

	job, err := m.CreateJob(ctx, ws, driver.JobConfig{Name: "j"})
	requireNoError(t, err)

	_, err = m.RunJobNow(ctx, ws, job)
	requireNoError(t, err)

	_, err = m.CreateClusterPolicy(ctx, ws, driver.ClusterPolicyConfig{Name: "pol"})
	requireNoError(t, err)

	_, err = m.SetPermissions(ctx, ws, "clusters", cl.ID, []driver.AccessControl{{UserName: "a", PermissionLevel: "CAN_MANAGE"}})
	requireNoError(t, err)

	return cl.ID
}

// counts returns how many objects a workspace lists, one number per kind.
func counts(t *testing.T, m *Mock, ws, clusterID string) string {
	t.Helper()

	ctx := context.Background()

	pools, err := m.ListInstancePools(ctx, ws)
	requireNoError(t, err)

	clusters, err := m.ListClusters(ctx, ws)
	requireNoError(t, err)

	jobs, err := m.ListJobs(ctx, ws)
	requireNoError(t, err)

	runs, err := m.ListRuns(ctx, ws, 0)
	requireNoError(t, err)

	policies, err := m.ListClusterPolicies(ctx, ws)
	requireNoError(t, err)

	libs, err := m.AllClusterLibraryStatuses(ctx, ws)
	requireNoError(t, err)

	perms, err := m.GetPermissions(ctx, ws, "clusters", clusterID)
	requireNoError(t, err)

	return fmt.Sprint(len(pools), len(clusters), len(jobs), len(runs), len(policies), len(libs), len(perms.AccessControlList))
}

const (
	oneOfEach = "1 1 1 1 1 1 1"
	nothing   = "0 0 0 0 0 0 0"
)

func TestDataPlanePerWorkspace(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	one, two := newWorkspace(t, m, "ws-one").WorkspaceID, newWorkspace(t, m, "ws-two").WorkspaceID
	cl := fill(t, m, one)

	assertEqual(t, oneOfEach, counts(t, m, one, cl))
	assertEqual(t, nothing, counts(t, m, two, cl))
	assertEqual(t, nothing, counts(t, m, "", cl))

	_, err := m.GetCluster(ctx, two, cl)
	assertEqual(t, true, errors.IsNotFound(err))
	assertEqual(t, true, errors.IsNotFound(m.EditCluster(ctx, two, cl, driver.ClusterConfig{})))
	assertEqual(t, true, errors.IsNotFound(m.PermanentDeleteCluster(ctx, two, cl)))
	assertEqual(t, true, errors.IsNotFound(m.InstallLibraries(ctx, two, cl, nil)))

	_, err = m.RunJobNow(ctx, two, 1)
	assertEqual(t, true, errors.IsNotFound(err))
	requireNoError(t, m.CancelAllRuns(ctx, two, 1))

	run, err := m.GetRun(ctx, one, 1)
	requireNoError(t, err)
	assertEqual(t, driver.ResultSuccess, run.ResultState)
}

func TestDataPlaneOfUnknownWorkspace(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateCluster(ctx, "1", driver.ClusterConfig{SparkVersion: "13.3", NodeTypeID: "nt"})
	assertEqual(t, true, errors.IsNotFound(err))

	_, err = m.ListClusters(ctx, "1")
	assertEqual(t, true, errors.IsNotFound(err))
}

// TestDefaultWorkspaceByID takes the id ResolveWorkspace gives for the default
// workspace, which ListWorkspaces does not have.
func TestDefaultWorkspaceByID(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	cl := fill(t, m, "")

	id, err := m.ResolveWorkspace(ctx, "")
	requireNoError(t, err)
	assertEqual(t, oneOfEach, counts(t, m, id, cl))

	all, err := m.ListWorkspaces(ctx)
	requireNoError(t, err)
	assertEqual(t, 0, len(all))
}

func TestDeletedWorkspaceLosesItsDataPlane(t *testing.T) {
	remove := map[string]func(m *Mock) error{
		"delete": func(m *Mock) error { return m.DeleteWorkspace(context.Background(), "rg-1", "ws-one") },
		"resource group": func(m *Mock) error {
			return m.Purge(context.Background(), scope.Scope{Subscription: "sub-1", ResourceGroup: "rg-1"})
		},
	}

	for name, fn := range remove {
		t.Run(name, func(t *testing.T) {
			m := newTestMock()
			ctx := context.Background()
			ws := newWorkspace(t, m, "ws-one")

			_, err := m.CreateOrUpdateVNetPeering(ctx, "rg-1", "ws-one", "peer", driver.VirtualNetworkPeeringConfig{})
			requireNoError(t, err)

			cl, kept := fill(t, m, ws.WorkspaceID), fill(t, m, "")
			requireNoError(t, fn(m))

			_, err = m.ListClusters(ctx, ws.WorkspaceID)
			assertEqual(t, true, errors.IsNotFound(err))
			assertEqual(t, oneOfEach, counts(t, m, "", kept))
			assertEqual(t, 0, m.vnetPeerings.Len())

			// The same name gets the same id, and must start empty.
			again := newWorkspace(t, m, "ws-one")
			assertEqual(t, ws.WorkspaceID, again.WorkspaceID)
			assertEqual(t, nothing, counts(t, m, again.WorkspaceID, cl))
		})
	}
}

func TestDataPlaneWorkspaceSurvivesRestore(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	ws := newWorkspace(t, m, "ws-one").WorkspaceID
	cl := fill(t, m, ws)

	seg, err := snapshottest.Take(ctx, m, snapshot.Options{})
	requireNoError(t, err)

	restored := newTestMock()
	requireNoError(t, restored.Restore(ctx, seg))
	assertEqual(t, oneOfEach, counts(t, restored, ws, cl))
	assertEqual(t, nothing, counts(t, restored, "", cl))
}

// TestConcurrentWorkspaces writes in two workspaces while a third is deleted
// and made again: every object stays in its workspace, and nothing outlives
// the workspace it was written to.
func TestConcurrentWorkspaces(t *testing.T) {
	const writes = 50

	m := newTestMock()
	ctx := context.Background()
	ids := []string{newWorkspace(t, m, "ws-one").WorkspaceID, newWorkspace(t, m, "ws-two").WorkspaceID}
	gone := newWorkspace(t, m, "ws-gone").WorkspaceID

	var wg sync.WaitGroup

	for _, ws := range append([]string{gone}, ids...) {
		wg.Go(func() {
			for range writes {
				_, err := m.CreateCluster(ctx, ws, driver.ClusterConfig{SparkVersion: "13.3", NodeTypeID: "nt"})
				if err != nil && (ws != gone || !errors.IsNotFound(err)) {
					t.Errorf("create in %s: %v", ws, err)
				}

				if _, err := m.ListClusters(ctx, ws); err != nil && ws != gone {
					t.Errorf("list in %s: %v", ws, err)
				}
			}
		})
	}

	wg.Go(func() {
		if err := m.DeleteWorkspace(ctx, "rg-1", "ws-gone"); err != nil {
			t.Errorf("delete: %v", err)
		}
	})
	wg.Wait()

	for _, ws := range ids {
		got, err := m.ListClusters(ctx, ws)
		requireNoError(t, err)
		assertEqual(t, writes, len(got))
	}

	assertEqual(t, len(ids)*writes, m.clusters.Len())
}
