package alloydb

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// TestReconcileProvisionsEngineBackedResources: a restored
// instance gets a database with its cluster's initial user.
func TestReconcileProvisionsEngineBackedResources(t *testing.T) {
	ctx := t.Context()

	made, again := &enginetest.Recorder{}, &enginetest.Recorder{Host: "127.0.0.2"}
	from, to := New(config.NewOptions(made.Options()...)), New(config.NewOptions(again.Options()...))

	if _, err := from.CreateAlloyDBCluster(ctx, rdsdriver.AlloyDBClusterConfig{
		ID: "c1", DatabaseVersion: "POSTGRES_15", InitialUser: "u", InitialPassword: "p",
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := from.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "primary", ClusterID: "c1"}); err != nil {
		t.Fatal(err)
	}

	enginetest.CheckReconcile(t, from, to, again,
		config.ProvisionRequest{InstanceID: "c1/primary", Engine: "POSTGRES_15", DBName: "primary", Username: "u", Password: "p"})

	if got := to.instanceExtra[instanceKey("c1", "primary")].IPAddress; got != again.Host {
		t.Errorf("address = %q, want %q", got, again.Host)
	}
}
