package cloudsql

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// TestReconcileProvisionsEngineBackedResources: a restored
// instance gets a database with the root password it has now.
func TestReconcileProvisionsEngineBackedResources(t *testing.T) {
	ctx := t.Context()

	made, again := &enginetest.Recorder{}, &enginetest.Recorder{Host: "127.0.0.2"}
	from, to := New(config.NewOptions(made.Options()...)), New(config.NewOptions(again.Options()...))

	if _, err := from.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID: "db", Engine: "POSTGRES_15", MasterUsername: "u", MasterUserPassword: "p",
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := from.ModifyInstance(ctx, "db", rdsdriver.ModifyInstanceInput{MasterUserPassword: "p2"}); err != nil {
		t.Fatal(err)
	}

	enginetest.CheckReconcile(t, from, to, again,
		config.ProvisionRequest{InstanceID: "db", Engine: "POSTGRES_15", Username: "u", Password: "p2"})

	if got, _ := to.instances.Get("db"); got.Endpoint != again.Host {
		t.Errorf("endpoint = %q, want %q", got.Endpoint, again.Host)
	}
}
