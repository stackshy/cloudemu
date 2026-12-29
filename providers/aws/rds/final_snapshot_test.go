package rds

import (
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

func mustCreate[T any](t *testing.T, _ *T, err error) {
	t.Helper()

	if err != nil {
		t.Fatal(err)
	}
}

func TestDeleteWithFinalSnapshot(t *testing.T) {
	m, ctx := newTestMock(), t.Context()

	for id, protected := range map[string]bool{"db": false, "kept": true} {
		inst, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: id, Engine: "mysql", DeletionProtection: protected})
		mustCreate(t, inst, err)

		cluster, err := m.CreateCluster(ctx, rdsdriver.ClusterConfig{ID: id, Engine: "aurora-mysql", DeletionProtection: protected})
		mustCreate(t, cluster, err)
	}

	const (
		reason    = "InvalidParameterCombination"
		noID      = "FinalDBSnapshotIdentifier is required unless SkipFinalSnapshot is true"
		protected = "Cannot delete protected DB Instance, please disable deletion protection and try again."
		clusterP  = "Cannot delete protected DB Cluster, please disable deletion protection and try again."
	)

	final := rdsdriver.FinalSnapshot{ID: "last"}

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{Name: "instance id", Reason: reason, Message: noID,
			Call: func() error { return m.DeleteInstanceWithSnapshot(ctx, "db", rdsdriver.FinalSnapshot{}) }},
		{Name: "instance", Reason: reason, Message: protected, Call: func() error { return m.DeleteInstance(ctx, "kept") }},
		{Name: "instance with snapshot", Reason: reason, Message: protected,
			Call: func() error { return m.DeleteInstanceWithSnapshot(ctx, "kept", final) }},
		{Name: "cluster id", Reason: reason, Message: noID,
			Call: func() error { return m.DeleteClusterWithSnapshot(ctx, "db", rdsdriver.FinalSnapshot{}) }},
		{Name: "cluster", Reason: reason, Message: clusterP, Call: func() error { return m.DeleteCluster(ctx, "kept") }},
		{Name: "cluster with snapshot", Reason: reason, Message: clusterP,
			Call: func() error { return m.DeleteClusterWithSnapshot(ctx, "kept", final) }},
	})

	if _, err := m.DescribeSnapshots(ctx, []string{"last"}, ""); !cerrors.IsNotFound(err) {
		t.Errorf("a refused delete left a snapshot: err = %v", err)
	}

	if err := m.DeleteInstanceWithSnapshot(ctx, "db", final); err != nil {
		t.Fatal(err)
	}

	if err := m.DeleteClusterWithSnapshot(ctx, "db", final); err != nil {
		t.Fatal(err)
	}

	snaps, err := m.DescribeSnapshots(ctx, []string{"last"}, "")
	if err != nil || len(snaps) != 1 || snaps[0].InstanceID != "db" {
		t.Errorf("instance snapshots = %v, %v", snaps, err)
	}

	clusterSnaps, err := m.DescribeClusterSnapshots(ctx, []string{"last"}, "")
	if err != nil || len(clusterSnaps) != 1 {
		t.Errorf("cluster snapshots = %v, %v", clusterSnaps, err)
	}

	for _, err := range []error{
		m.DeleteInstanceWithSnapshot(ctx, "db", final), m.DeleteClusterWithSnapshot(ctx, "db", final),
	} {
		if !cerrors.IsNotFound(err) {
			t.Errorf("second delete: err = %v, want not found", err)
		}
	}
}

// TestRefusedClusterDeleteLeavesNoSnapshot deletes a cluster that still has a
// member.
func TestRefusedClusterDeleteLeavesNoSnapshot(t *testing.T) {
	m, ctx := newTestMock(), t.Context()

	cluster, err := m.CreateCluster(ctx, rdsdriver.ClusterConfig{ID: "cl", Engine: "aurora-mysql"})
	mustCreate(t, cluster, err)

	inst, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "member", Engine: "aurora-mysql", ClusterID: "cl"})
	mustCreate(t, inst, err)

	if err := m.DeleteClusterWithSnapshot(ctx, "cl", rdsdriver.FinalSnapshot{ID: "last"}); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("err = %v, want a failed precondition", err)
	}

	if snaps, err := m.DescribeClusterSnapshots(ctx, []string{"last"}, ""); err != nil || len(snaps) != 0 {
		t.Errorf("snapshots = %v, %v, want none", snaps, err)
	}
}
