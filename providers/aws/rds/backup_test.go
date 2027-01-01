package rds_test

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/aws/rds"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// TestImportedSnapshots copies encrypted snapshots to another Region. The copy
// stays encrypted, but not with the key of the source's Region, and does not
// share memory with what the import returned.
func TestImportedSnapshots(t *testing.T) {
	const key = "arn:aws:kms:us-east-1:123456789012:key/k"

	ctx := context.Background()
	east := rds.New(config.NewOptions(config.WithRegion("us-east-1")))
	west := rds.New(config.NewOptions(config.WithRegion("us-west-2")))
	check := func(err error) {
		t.Helper()

		if err != nil {
			t.Fatal(err)
		}
	}

	_, err := east.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID: "db", Engine: "postgres", InstanceClass: "db.t3.medium", AllocatedStorage: 20,
		MasterUsername: "root", MasterUserPassword: "password123", StorageEncrypted: true, KmsKeyID: key,
	})
	check(err)
	_, err = east.CreateSnapshot(ctx, rdsdriver.SnapshotConfig{ID: "s", InstanceID: "db"})
	check(err)
	_, err = east.CreateCluster(ctx, rdsdriver.ClusterConfig{
		ID: "c", Engine: "aurora-postgresql", MasterUsername: "root", MasterUserPassword: "password123",
		StorageEncrypted: true, KmsKeyID: key,
	})
	check(err)
	_, err = east.CreateClusterSnapshot(ctx, rdsdriver.ClusterSnapshotConfig{ID: "cs", ClusterID: "c"})
	check(err)

	snap, err := west.ImportSnapshotFrom(ctx, east, "s", "copy", map[string]string{"a": "1"})
	check(err)
	cluster, err := west.ImportClusterSnapshotFrom(ctx, east, "cs", "copy", map[string]string{"a": "1"})
	check(err)

	snap.Tags["a"], cluster.Tags["a"] = "changed", "changed"

	snaps, err := west.DescribeSnapshots(ctx, []string{"copy"}, "")
	check(err)
	clusters, err := west.DescribeClusterSnapshots(ctx, []string{"copy"}, "")
	check(err)

	if s := snaps[0]; s.Tags["a"] != "1" || !s.Encrypted || s.KmsKeyID == "" || s.KmsKeyID == key {
		t.Errorf("stored snapshot = %+v", s)
	}

	if s := clusters[0]; s.Tags["a"] != "1" || !s.Encrypted || s.KmsKeyID == "" || s.KmsKeyID == key {
		t.Errorf("stored cluster snapshot = %+v", s)
	}
}
