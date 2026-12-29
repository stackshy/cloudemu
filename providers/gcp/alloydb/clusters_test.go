package alloydb

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

func TestUpdateAlloyDBBackup(t *testing.T) {
	m, ctx := newPolicyCluster(t), context.Background()

	_, err := m.CreateClusterSnapshot(ctx, rdsdriver.ClusterSnapshotConfig{
		ID: "b1", ClusterID: "c1", Description: "why", DisplayName: "B", Tags: map[string]string{"env": "prod"},
	})
	requireNoError(t, err)

	empty, name := "", "Archive"

	got, err := m.UpdateAlloyDBBackup(ctx, "b1", rdsdriver.AlloyDBBackupUpdate{Description: &empty})
	requireNoError(t, err)
	assertEqual(t, "", got.Description)
	assertEqual(t, "B", got.DisplayName)
	assertEqual(t, "prod", got.Tags["env"])

	got, err = m.UpdateAlloyDBBackup(ctx, "b1", rdsdriver.AlloyDBBackupUpdate{DisplayName: &name, Tags: map[string]string{}})
	requireNoError(t, err)
	assertEqual(t, "Archive", got.DisplayName)
	assertEqual(t, 0, len(got.Tags))

	if _, err := m.UpdateAlloyDBBackup(ctx, "missing", rdsdriver.AlloyDBBackupUpdate{}); !cerrors.IsNotFound(err) {
		t.Errorf("missing backup: err = %v, want NotFound", err)
	}
}

func TestDescribeMissingBackup(t *testing.T) {
	_, err := New(config.NewOptions()).DescribeClusterSnapshots(t.Context(), []string{"none"}, "")
	if !cerrors.IsNotFound(err) || cerrors.Message(err) != "backup none not found" {
		t.Errorf("err = %v, want NotFound", err)
	}
}
