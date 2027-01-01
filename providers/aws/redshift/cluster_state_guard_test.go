package redshift

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

func assertInvalidState(t *testing.T, step string, err error) {
	t.Helper()

	if !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("%s: err = %v, want FailedPrecondition", step, err)
	}
}

// checkGuarded runs every change that needs an available cluster against c1.
func checkGuarded(t *testing.T, m *Mock, state string) {
	t.Helper()

	ctx := context.Background()

	for _, in := range []rdbdriver.ModifyInstanceInput{
		{NodeType: "ra3.4xlarge", NumberOfNodes: 4}, {NumberOfNodes: 4}, {Port: 5440}, {MasterUserPassword: "NewPassw0rd"},
		{NewClusterID: "c2"}, {PreferredMaintenanceWindow: "sun:01:00-sun:02:00"},
	} {
		_, err := m.ModifyCluster(ctx, "c1", in)
		assertInvalidState(t, "modify "+state, err)
	}

	assertInvalidState(t, "reboot "+state, m.RebootCluster(ctx, "c1"))

	_, err := m.CreateClusterSnapshot(ctx, rdbdriver.ClusterSnapshotConfig{ID: "s1", ClusterID: "c1"})
	assertInvalidState(t, "snapshot "+state, err)
}

// A paused cluster cannot be changed, and a refused change leaves no event,
// metric or new setting behind.
func TestPausedClusterCannotBeChanged(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateCluster(ctx, rdbdriver.ClusterConfig{ID: "c1", NodeType: "ra3.xlplus", NumberOfNodes: 2})
	requireNoError(t, err)
	_, err = m.PauseCluster(ctx, "c1")
	requireNoError(t, err)

	rec := &cpuRecorder{}
	m.SetMonitoring(rec)

	before := eventIDs(t, m, "cluster", "c1")
	checkGuarded(t, m, "paused")
	assertEqual(t, before, eventIDs(t, m, "cluster", "c1"))
	assertEqual(t, 0, len(rec.values))

	got, err := m.DescribeClusters(ctx, []string{"c1"})
	requireNoError(t, err)
	assertEqual(t, "paused", got[0].State)
	assertEqual(t, "ra3.xlplus", got[0].NodeType)
	assertEqual(t, 2, got[0].NumberOfNodes)

	// A final snapshot is still allowed.
	requireNoError(t, m.DeleteClusterWithSnapshot(ctx, "c1", rdbdriver.FinalSnapshot{ID: "final"}))
}

// A cluster that is still being created can be changed only once it is
// available, and its events stay in order.
func TestCreatingClusterCannotBeChanged(t *testing.T) {
	m, fc := newAsyncMock()
	ctx := context.Background()

	_, err := m.CreateCluster(ctx, rdbdriver.ClusterConfig{ID: "c1", NodeType: "ra3.xlplus", NumberOfNodes: 2})
	requireNoError(t, err)
	checkGuarded(t, m, "creating")
	assertEqual(t, "creating", clusterState(t, m, "c1"))

	fc.Advance(settle.DefaultClusterSettle)
	requireNoError(t, m.RebootCluster(ctx, "c1"))

	_, err = m.ModifyCluster(ctx, "c1", rdbdriver.ModifyInstanceInput{NumberOfNodes: 4})
	requireNoError(t, err)
	checkGuarded(t, m, "resizing")

	fc.Advance(settle.DefaultWarehouseResize)

	_, err = m.ModifyCluster(ctx, "c1", rdbdriver.ModifyInstanceInput{NumberOfNodes: 2})
	requireNoError(t, err)
}
