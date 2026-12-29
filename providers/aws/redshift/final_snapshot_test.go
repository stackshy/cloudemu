package redshift

import (
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

func TestDeleteClusterWithFinalSnapshot(t *testing.T) {
	m, ctx := newTestMock(), t.Context()

	if _, err := m.CreateCluster(ctx, rdbdriver.ClusterConfig{ID: "wh", MasterUsername: "admin"}); err != nil {
		t.Fatal(err)
	}

	drivertest.RunRefusals(t, []drivertest.Refusal{{
		Name: "no id", Reason: "InvalidParameterCombination",
		Message: "FinalClusterSnapshotIdentifier is required unless SkipFinalClusterSnapshot is true",
		Call:    func() error { return m.DeleteClusterWithSnapshot(ctx, "wh", rdbdriver.FinalSnapshot{}) },
	}})

	if err := m.DeleteClusterWithSnapshot(ctx, "wh", rdbdriver.FinalSnapshot{ID: "last"}); err != nil {
		t.Fatal(err)
	}

	if snaps, err := m.DescribeClusterSnapshots(ctx, []string{"last"}, ""); err != nil || len(snaps) != 1 {
		t.Errorf("snapshots = %v, %v, want the final one", snaps, err)
	}

	if err := m.DeleteClusterWithSnapshot(ctx, "wh", rdbdriver.FinalSnapshot{Skip: true}); !cerrors.IsNotFound(err) {
		t.Errorf("second delete: err = %v, want not found", err)
	}
}
