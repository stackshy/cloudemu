package gke

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	gkedriver "github.com/stackshy/cloudemu/v2/services/gke/driver"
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
