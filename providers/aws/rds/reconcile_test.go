package rds

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// TestReconcileProvisionsEngineBackedResources: a restored
// instance gets a database under its engine name, the members of a cluster share
// one, a replica gets none, and an engine-less family is left alone.
func TestReconcileProvisionsEngineBackedResources(t *testing.T) {
	ctx := t.Context()

	made, again := &enginetest.Recorder{}, &enginetest.Recorder{Host: "127.0.0.2"}
	from, to := New(config.NewOptions(made.Options()...)), New(config.NewOptions(again.Options()...))

	if _, err := from.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID: "db", Engine: "postgres", DBName: "app", MasterUsername: "u", MasterUserPassword: "password",
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := from.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID: "maria", Engine: "mariadb", MasterUsername: "u", MasterUserPassword: "password",
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := from.CreateDBInstanceReadReplica(ctx, rdsdriver.ReadReplicaConfig{
		ID: "replica", SourceInstanceID: "db",
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := from.CreateSnapshot(ctx, rdsdriver.SnapshotConfig{ID: "snap", InstanceID: "db"}); err != nil {
		t.Fatal(err)
	}

	if _, err := from.RestoreInstanceFromSnapshot(ctx, rdsdriver.RestoreInstanceInput{NewInstanceID: "copy", SnapshotID: "snap"}); err != nil {
		t.Fatal(err)
	}

	if _, err := from.CreateCluster(ctx, rdsdriver.ClusterConfig{
		ID: "aurora", Engine: "aurora-postgresql", MasterUsername: "cu", MasterUserPassword: "cp",
	}); err != nil {
		t.Fatal(err)
	}

	for _, id := range []string{"m1", "m2"} {
		if _, err := from.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: id, Engine: "aurora-postgresql", ClusterID: "aurora"}); err != nil {
			t.Fatal(err)
		}
	}

	enginetest.CheckReconcile(t, from, to, again,
		config.ProvisionRequest{InstanceID: "db", Engine: "postgres", DBName: "app", Username: "u", Password: "password"},
		config.ProvisionRequest{InstanceID: "copy", Engine: "postgres", DBName: "copy", Username: "u", Password: "password"},
		config.ProvisionRequest{InstanceID: "aurora", Engine: "aurora-postgresql", DBName: "aurora", Username: "cu", Password: "cp"})

	for _, id := range []string{"db", "replica", "copy", "m1", "m2"} {
		if got, _ := to.instances.Get(id); got.Endpoint != again.Host {
			t.Errorf("endpoint of %s = %q, want %q", id, got.Endpoint, again.Host)
		}
	}
}
