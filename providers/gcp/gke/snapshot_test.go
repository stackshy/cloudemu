package gke

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	"github.com/stackshy/cloudemu/v2/providers/gcp/compute"
	"github.com/stackshy/cloudemu/v2/providers/gcp/loadbalancer"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	gkedriver "github.com/stackshy/cloudemu/v2/services/gke/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stretchr/testify/require"
)

// TestSnapshotRoundTripGKE proves the mock serializes its clusters, node pools,
// and operations and restores them into a fresh mock identity-preservingly:
// re-snapshotting yields byte-identical JSON and the seeded cluster and node
// pool come back under their original ids (node pools keyed "cluster/nodePool").
func TestSnapshotRoundTripGKE(t *testing.T) {
	ctx := context.Background()
	src := newTestMock()

	if _, _, err := src.CreateCluster(ctx, &gkedriver.CreateClusterInput{
		Name: "c1", Location: "us-central1", InitialNodeCount: int64Ptr(1),
	}); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	if _, _, err := src.CreateNodePool(ctx, "us-central1", "c1", &gkedriver.NodePoolSpec{
		Name: "pool-1", InitialNodeCount: int64Ptr(2), MachineType: "e2-standard-4",
	}); err != nil {
		t.Fatalf("CreateNodePool: %v", err)
	}

	data, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	dst := newTestMock()
	if err := dst.Restore(ctx, data); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	data2, err := snapshottest.Take(ctx, dst, snapshot.Options{IncludeBodies: true})
	if err != nil {
		t.Fatalf("re-Snapshot: %v", err)
	}

	if string(data.State) != string(data2.State) {
		t.Fatalf("snapshot not stable across restore:\n%s\nvs\n%s", data.State, data2.State)
	}

	c, err := dst.GetCluster(ctx, "us-central1", "c1")
	if err != nil {
		t.Fatalf("GetCluster after restore: %v", err)
	}

	if c.Name != "c1" {
		t.Fatalf("restored cluster name = %q, want c1", c.Name)
	}

	pool, err := dst.GetNodePool(ctx, "us-central1", "c1", "pool-1")
	if err != nil {
		t.Fatalf("GetNodePool after restore: %v", err)
	}

	if pool.NodeCount != 2 {
		t.Fatalf("restored node pool count = %d, want 2", pool.NodeCount)
	}
}

// TestSnapshotEmptyGKE confirms a fresh mock snapshots and restores cleanly.
func TestSnapshotEmptyGKE(t *testing.T) {
	ctx := context.Background()
	src := newTestMock()

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	dst := newTestMock()
	if err := dst.Restore(ctx, data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
}

// A cluster of an old snapshot has no versions and reads with the default ones.
func TestRestoreFillsVersions(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	old := `{"clusters":{"us-central1/c1":{"Name":"c1","Location":"us-central1"}}}`
	if err := m.Restore(ctx, snapshot.Segment{State: []byte(old)}); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	list, err := m.ListClusters(ctx, "-")
	if err != nil || len(list) != 1 {
		t.Fatalf("ListClusters = %d, %v, want 1", len(list), err)
	}

	assertEqual(t, gkedriver.StubMasterVer, list[0].MasterVersion)
	assertEqual(t, gkedriver.StubMasterVer, list[0].NodeVersion)
}

func loadPoolBundle(t *testing.T, src *Mock, gce *compute.Mock) (*Mock, *compute.Mock, *loadbalancer.Mock) {
	t.Helper()

	ctx := t.Context()
	bundle, err := persisttest.Save(ctx, persist.Services{"gke": src, "gce": gce}, persist.Options{})
	require.NoError(t, err)

	dst := newTestMock()
	restored := compute.New(dst.opts)
	lb := loadbalancer.New(dst.opts)
	restored.SetInstanceGroups(lb)
	dst.SetNodeGroups(restored)
	require.NoError(t, persisttest.Load(ctx, persist.Services{"gke": dst, "gce": restored}, bundle))

	return dst, restored, lb
}

func TestNodeGroupsKeepCreationProject(t *testing.T) {
	const loc, zone, next = "us-central1", "us-central1-a", "us-central1-b"
	const project = "other-project"

	ctx, src := t.Context(), newTestMock()
	scoped := scope.WithProject(ctx, project)
	gce := compute.New(src.opts)
	src.SetNodeGroups(gce)
	_, _, err := src.CreateCluster(scoped, &gkedriver.CreateClusterInput{
		Name: "host", Location: loc, Locations: []string{zone},
		NodePools: []gkedriver.NodePoolSpec{{Name: "first"}},
	})
	require.NoError(t, err)
	_, _, err = src.CreateNodePool(scoped, loc, "host", &gkedriver.NodePoolSpec{Name: "extra"})
	require.NoError(t, err)

	first := gkedriver.InstanceGroupName(loc, "host", "first")
	extra := gkedriver.InstanceGroupName(loc, "host", "extra")
	_, err = src.SetNodePoolSize(ctx, loc, "host", "first", 4)
	require.NoError(t, err)
	got, err := gce.GetInstanceGroupManagerGCP(ctx, project, zone, first)
	require.NoError(t, err)
	require.Equal(t, 4, got.TargetSize)
	require.False(t, gce.HasNodeGroupGCP("", zone, first))

	// Even a pool with no group at save time must remember where to recreate it.
	require.NoError(t, gce.DeleteInstanceGroupManagerGCP(ctx, project, zone, extra))
	dst, restored, lb := loadPoolBundle(t, src, gce)
	_, err = dst.SetLocations(ctx, loc, "host", []string{next})
	require.NoError(t, err)
	require.False(t, lb.HasGCPManagedInstanceGroup(project, zone, first))
	for _, name := range []string{first, extra} {
		require.True(t, restored.HasNodeGroupGCP(project, next, name))
		require.False(t, restored.HasNodeGroupGCP("", next, name))
	}

	_, err = dst.DeleteNodePool(ctx, loc, "host", "extra")
	require.NoError(t, err)
	require.False(t, restored.HasNodeGroupGCP(project, next, extra))
	require.False(t, lb.HasGCPManagedInstanceGroup(project, next, extra))
	_, err = dst.DeleteCluster(ctx, loc, "host")
	require.NoError(t, err)
	require.False(t, restored.HasNodeGroupGCP(project, next, first))
	require.False(t, lb.HasGCPManagedInstanceGroup(project, next, first))
}

// Development stores the pool without a project and the groups with GKE's
// derived names and base instance name, but without the ownership flag.
func TestRestoreNodeGroupsWithoutOwnership(t *testing.T) {
	const loc, project = "us-central1", "other-project"
	zones := []string{"us-central1-a", "us-central1-b"}
	ctx, src := t.Context(), newTestMock()
	_, _, err := src.CreateCluster(ctx, &gkedriver.CreateClusterInput{
		Name: "host", Location: loc, Locations: zones,
		NodePools: []gkedriver.NodePoolSpec{{Name: "pool", InitialNodeCount: int64Ptr(2)}},
	})
	require.NoError(t, err)
	require.True(t, src.nodePools.Update(nodePoolKey(loc, "host", "pool"), func(np gkedriver.NodePool) gkedriver.NodePool {
		np.GroupProject = ""

		return np
	}))

	gce := compute.New(src.opts)
	name := gkedriver.InstanceGroupName(loc, "host", "pool")
	for _, zone := range zones {
		require.NoError(t, gce.CreateInstanceGroupManagerGCP(ctx, computedriver.GCPInstanceGroupManager{
			Project: project, Zone: zone, Name: name, BaseInstanceName: "gke-host-pool", TargetSize: 2,
		}))
	}

	// Neither a matching name outside the pool's zones nor an unrelated
	// manager in another project belongs to this pool.
	require.NoError(t, gce.CreateInstanceGroupManagerGCP(ctx, computedriver.GCPInstanceGroupManager{
		Project: project, Zone: "us-central1-c", Name: name, BaseInstanceName: "gke-host-pool",
	}))
	require.NoError(t, gce.CreateInstanceGroupManagerGCP(ctx, computedriver.GCPInstanceGroupManager{
		Zone: zones[0], Name: name, BaseInstanceName: "other",
	}))

	dst, restored, lb := loadPoolBundle(t, src, gce)
	for _, zone := range zones {
		require.True(t, restored.HasNodeGroupGCP(project, zone, name))
	}

	_, err = dst.SetNodePoolSize(ctx, loc, "host", "pool", 5)
	require.NoError(t, err)
	for _, zone := range zones {
		got, getErr := restored.GetInstanceGroupManagerGCP(ctx, project, zone, name)
		require.NoError(t, getErr)
		require.Equal(t, 5, got.TargetSize)
	}

	_, err = dst.DeleteNodePool(ctx, loc, "host", "pool")
	require.NoError(t, err)
	for _, zone := range zones {
		require.False(t, lb.HasGCPManagedInstanceGroup(project, zone, name))
	}

	other, err := restored.GetInstanceGroupManagerGCP(ctx, "", zones[0], name)
	require.NoError(t, err)
	require.False(t, other.NodePool)
	outside, err := restored.GetInstanceGroupManagerGCP(ctx, project, "us-central1-c", name)
	require.NoError(t, err)
	require.False(t, outside.NodePool)
	_, _, err = dst.CreateNodePool(scope.WithProject(ctx, project), loc, "host", &gkedriver.NodePoolSpec{Name: "pool"})
	require.NoError(t, err)
}
