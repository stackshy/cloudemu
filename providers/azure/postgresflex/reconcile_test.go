package postgresflex

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// TestReconcileProvisionsEngineBackedResources: a restored
// server gets a database with the password it has now. One made from a backup
// never had a database.
func TestReconcileProvisionsEngineBackedResources(t *testing.T) {
	ctx := t.Context()

	made, again := &enginetest.Recorder{}, &enginetest.Recorder{Host: "127.0.0.2"}
	from, to := New(config.NewOptions(made.Options()...)), New(config.NewOptions(again.Options()...))

	if _, err := from.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID: "db1", Engine: "postgres", MasterUsername: "u", MasterUserPassword: "p",
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := from.ModifyInstance(ctx, "db1", rdsdriver.ModifyInstanceInput{MasterUserPassword: "p2"}); err != nil {
		t.Fatal(err)
	}

	if _, err := from.CreateSnapshot(ctx, rdsdriver.SnapshotConfig{ID: "snap", InstanceID: "db1"}); err != nil {
		t.Fatal(err)
	}

	if _, err := from.RestoreInstanceFromSnapshot(ctx, rdsdriver.RestoreInstanceInput{NewInstanceID: "copy", SnapshotID: "snap"}); err != nil {
		t.Fatal(err)
	}

	enginetest.CheckReconcile(t, from, to, again,
		config.ProvisionRequest{InstanceID: "db1", Engine: "postgres", Username: "u", Password: "p2"})

	if got, _ := to.instances.Get("db1"); got.Endpoint != again.Host {
		t.Errorf("endpoint = %q, want %q", got.Endpoint, again.Host)
	}
}
