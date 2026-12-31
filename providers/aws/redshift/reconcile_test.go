package redshift

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// TestReconcileProvisionsEngineBackedResources: a restored
// cluster gets a database with the name and the password it was made with. One
// made from a cluster snapshot never had a database.
func TestReconcileProvisionsEngineBackedResources(t *testing.T) {
	ctx := t.Context()

	made, again := &enginetest.Recorder{}, &enginetest.Recorder{Host: "127.0.0.2"}
	from, to := New(config.NewOptions(made.Options()...)), New(config.NewOptions(again.Options()...))

	if _, err := from.CreateCluster(ctx, rdbdriver.ClusterConfig{
		ID: "wh", MasterUsername: "u", MasterUserPassword: "Passw0rd1",
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := from.ModifyCluster(ctx, "wh", rdbdriver.ModifyInstanceInput{MasterUserPassword: "Passw0rd2"}); err != nil {
		t.Fatal(err)
	}

	if _, err := from.CreateClusterSnapshot(ctx, rdbdriver.ClusterSnapshotConfig{ID: "snap", ClusterID: "wh"}); err != nil {
		t.Fatal(err)
	}

	if _, err := from.RestoreClusterFromSnapshot(ctx, rdbdriver.RestoreClusterInput{NewClusterID: "copy", SnapshotID: "snap"}); err != nil {
		t.Fatal(err)
	}

	enginetest.CheckReconcile(t, from, to, again,
		config.ProvisionRequest{InstanceID: "wh", Engine: "redshift", DBName: "wh", Username: "u", Password: "Passw0rd2"})

	if got, _ := to.clusters.Get("wh"); got.Endpoint != again.Host {
		t.Errorf("endpoint = %q, want %q", got.Endpoint, again.Host)
	}
}
