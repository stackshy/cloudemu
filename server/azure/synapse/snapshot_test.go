package synapse_test

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/synapse/armsynapse"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	azureprovider "github.com/stackshy/cloudemu/v2/providers/azure"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

func synapseFactory(t *testing.T, p *azureprovider.Provider) *armsynapse.ClientFactory {
	t.Helper()

	ts := httptest.NewTLSServer(azureserver.NewFromProvider(p))
	t.Cleanup(ts.Close)
	ensureRG(t, ts, subID, rgName)

	f, err := armsynapse.NewClientFactory(subID, sdkconfig.AzureCredential(), clientOpts(ts))
	if err != nil {
		t.Fatal(err)
	}

	return f
}

// TestSynapseAfterRestore checks a workspace with a paused SQL pool, a Spark
// pool and an integration runtime is served after its provider's state is
// restored into a fresh one, read back with the real SDK, and that the
// snapshot holds no admin password.
func TestSynapseAfterRestore(t *testing.T) {
	const password = "Sup3r-secret-pw"

	ctx := context.Background()
	src := cloudemu.NewAzure(config.WithAzureSubscriptions(subID))
	f := synapseFactory(t, src)

	ws, err := f.NewWorkspacesClient().BeginCreateOrUpdate(ctx, rgName, wsName, armsynapse.Workspace{
		Location: to.Ptr("eastus"), Tags: map[string]*string{"env": to.Ptr("prod")},
		Properties: &armsynapse.WorkspaceProperties{
			DefaultDataLakeStorage: &armsynapse.DataLakeStorageAccountDetails{
				AccountURL: to.Ptr("https://lake.dfs.core.windows.net"), Filesystem: to.Ptr("fs"),
			},
			SQLAdministratorLogin: to.Ptr("sqladmin"), SQLAdministratorLoginPassword: to.Ptr(password),
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := ws.PollUntilDone(ctx, nil); err != nil {
		t.Fatal(err)
	}

	createChildren(ctx, t, f)

	seg, err := snapshottest.Take(ctx, src.Synapse, snapshot.Options{IncludeBodies: true})
	if err != nil {
		t.Fatal(err)
	}

	if strings.Contains(string(seg.State), password) {
		t.Fatal("the snapshot holds the SQL admin password")
	}

	dst := cloudemu.NewAzure(config.WithAzureSubscriptions(subID))
	if err := snapshottest.Copy(ctx, src, dst); err != nil {
		t.Fatal(err)
	}

	r := synapseFactory(t, dst)

	got, err := r.NewWorkspacesClient().Get(ctx, rgName, wsName, nil)
	if err != nil || *got.Tags["env"] != "prod" || *got.Properties.SQLAdministratorLogin != "sqladmin" {
		t.Fatalf("Get workspace after restore = %+v, %v", got.Workspace, err)
	}

	pool, err := r.NewSQLPoolsClient().Get(ctx, rgName, wsName, "dwpool", nil)
	if err != nil || *pool.Properties.Status != "Paused" || *pool.SKU.Name != "DW100c" {
		t.Fatalf("Get SQL pool after restore = %+v, %v", pool.SQLPool, err)
	}

	spark, err := r.NewBigDataPoolsClient().Get(ctx, rgName, wsName, "spark", nil)
	if err != nil || *spark.Properties.NodeCount != 3 {
		t.Fatalf("Get Spark pool after restore = %+v, %v", spark.BigDataPoolResourceInfo, err)
	}

	ir, err := r.NewIntegrationRuntimesClient().Get(ctx, rgName, wsName, "ir", nil)
	if err != nil {
		t.Fatalf("Get integration runtime after restore: %v", err)
	}

	if m, ok := ir.Properties.(*armsynapse.ManagedIntegrationRuntime); !ok || *m.Description != "managed IR" {
		t.Fatalf("integration runtime after restore = %T %+v", ir.Properties, ir.Properties)
	}
}

func createChildren(ctx context.Context, t *testing.T, f *armsynapse.ClientFactory) {
	t.Helper()

	pools := f.NewSQLPoolsClient()

	sp, err := pools.BeginCreate(ctx, rgName, wsName, "dwpool", armsynapse.SQLPool{
		Location: to.Ptr("eastus"), SKU: &armsynapse.SKU{Name: to.Ptr("DW100c"), Tier: to.Ptr("DataWarehouse")},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := sp.PollUntilDone(ctx, nil); err != nil {
		t.Fatal(err)
	}

	pause, err := pools.BeginPause(ctx, rgName, wsName, "dwpool", nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := pause.PollUntilDone(ctx, nil); err != nil {
		t.Fatal(err)
	}

	bd, err := f.NewBigDataPoolsClient().BeginCreateOrUpdate(ctx, rgName, wsName, "spark", armsynapse.BigDataPoolResourceInfo{
		Location:   to.Ptr("eastus"),
		Properties: &armsynapse.BigDataPoolResourceProperties{NodeCount: to.Ptr[int32](3), SparkVersion: to.Ptr("3.3")},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := bd.PollUntilDone(ctx, nil); err != nil {
		t.Fatal(err)
	}

	ir, err := f.NewIntegrationRuntimesClient().BeginCreate(ctx, rgName, wsName, "ir", armsynapse.IntegrationRuntimeResource{
		Properties: &armsynapse.ManagedIntegrationRuntime{
			Type: to.Ptr(armsynapse.IntegrationRuntimeTypeManaged), Description: to.Ptr("managed IR"),
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := ir.PollUntilDone(ctx, nil); err != nil {
		t.Fatal(err)
	}
}
