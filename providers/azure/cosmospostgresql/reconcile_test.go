package cosmospostgresql

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	cpgdriver "github.com/stackshy/cloudemu/v2/services/cosmospostgresql/driver"
)

// TestReconcileProvisionsEngineBackedResources: a restored
// cluster gets a coordinator database with its administrator password, and a read
// replica gets none.
func TestReconcileProvisionsEngineBackedResources(t *testing.T) {
	ctx := t.Context()

	made, again := &enginetest.Recorder{}, &enginetest.Recorder{Host: "127.0.0.2"}
	from, to := New(config.NewOptions(made.Options()...)), New(config.NewOptions(again.Options()...))

	src, _, err := from.CreateOrUpdateCluster(ctx, cpgdriver.CreateClusterConfig{
		Name: "pg1", ResourceGroup: "rg1", Location: "eastus", AdministratorLoginPassword: "p",
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, _, err := from.CreateOrUpdateCluster(ctx, cpgdriver.CreateClusterConfig{
		Name: "pg2", ResourceGroup: "rg1", Location: "eastus", SourceResourceID: from.clusterResourceID("rg1", src.Name),
	}); err != nil {
		t.Fatal(err)
	}

	enginetest.CheckReconcile(t, from, to, again,
		config.ProvisionRequest{InstanceID: "pg1", Engine: enginePostgres, DBName: citusRole, Username: citusRole, Password: "p"})

	if got := to.coordinatorHosts[clusterKey("rg1", "pg1")]; got != again.Host {
		t.Errorf("coordinator host = %q, want %q", got, again.Host)
	}
}
