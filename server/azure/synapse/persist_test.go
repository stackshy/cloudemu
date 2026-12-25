package synapse_test

import (
	"context"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/synapse/armsynapse"

	"github.com/stackshy/cloudemu/v2/server/azure/synapse"
)

func synapseFactory(t *testing.T, h *synapse.Handler) *armsynapse.ClientFactory {
	t.Helper()

	ts := httptest.NewTLSServer(h)
	t.Cleanup(ts.Close)

	f, err := armsynapse.NewClientFactory(subID, fakeCred{}, clientOpts(ts))
	if err != nil {
		t.Fatal(err)
	}

	return f
}

// TestHandlerStateRoundTrip checks a workspace with a paused SQL pool, a
// Spark pool and an integration runtime survives ExportState and ImportState
// into a fresh handler, read back with the real SDK, and that the snapshot
// holds no admin password.
func TestHandlerStateRoundTrip(t *testing.T) {
	const password = "Sup3r-secret-pw"

	ctx := context.Background()
	src := synapse.New()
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

	raw, err := src.ExportState(true)
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	if strings.Contains(string(raw), password) {
		t.Fatal("the snapshot holds the SQL admin password")
	}

	dst := synapse.New()
	if err := dst.ImportState(raw); err != nil {
		t.Fatalf("import: %v", err)
	}

	r := synapseFactory(t, dst)

	got, err := r.NewWorkspacesClient().Get(ctx, rgName, wsName, nil)
	if err != nil || *got.Tags["env"] != "prod" || *got.Properties.SQLAdministratorLogin != "sqladmin" {
		t.Fatalf("Get workspace after import = %+v, %v", got.Workspace, err)
	}

	pool, err := r.NewSQLPoolsClient().Get(ctx, rgName, wsName, "dwpool", nil)
	if err != nil || *pool.Properties.Status != "Paused" || *pool.SKU.Name != "DW100c" {
		t.Fatalf("Get SQL pool after import = %+v, %v", pool.SQLPool, err)
	}

	spark, err := r.NewBigDataPoolsClient().Get(ctx, rgName, wsName, "spark", nil)
	if err != nil || *spark.Properties.NodeCount != 3 {
		t.Fatalf("Get Spark pool after import = %+v, %v", spark.BigDataPoolResourceInfo, err)
	}

	ir, err := r.NewIntegrationRuntimesClient().Get(ctx, rgName, wsName, "ir", nil)
	if err != nil {
		t.Fatalf("Get integration runtime after import: %v", err)
	}

	if m, ok := ir.Properties.(*armsynapse.ManagedIntegrationRuntime); !ok || *m.Description != "managed IR" {
		t.Fatalf("integration runtime after import = %T %+v", ir.Properties, ir.Properties)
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

// TestImportStateWithoutChildMaps checks a workspace whose collections are
// absent from the snapshot still takes new children, and a broken blob is an
// error.
func TestImportStateWithoutChildMaps(t *testing.T) {
	ctx := context.Background()
	h := synapse.New()

	raw := `{"workspaces":[{"Subscription":"` + subID + `","ResourceGroup":"` + rgName + `","Name":"` + wsName + `","Location":"eastus"}]}`
	if err := h.ImportState([]byte(raw)); err != nil {
		t.Fatalf("import: %v", err)
	}

	createChildren(ctx, t, synapseFactory(t, h))

	if err := h.ImportState([]byte(`{`)); err == nil {
		t.Fatal("import of a broken blob succeeded, want an error")
	}
}

// TestExportStateConcurrent exports while requests create workspaces and SQL
// pools, as the persist flusher does; run with -race.
func TestExportStateConcurrent(t *testing.T) {
	ctx := context.Background()
	h := synapse.New()
	f := synapseFactory(t, h)

	var wg sync.WaitGroup

	for i := range 4 {
		wg.Go(func() {
			name := "ws" + strconv.Itoa(i)

			p, err := f.NewWorkspacesClient().BeginCreateOrUpdate(ctx, rgName, name, armsynapse.Workspace{Location: to.Ptr("eastus")}, nil)
			if err == nil {
				_, err = p.PollUntilDone(ctx, nil)
			}

			if err == nil {
				var sp *runtime.Poller[armsynapse.SQLPoolsClientCreateResponse]

				sp, err = f.NewSQLPoolsClient().BeginCreate(ctx, rgName, name, "dw", armsynapse.SQLPool{Location: to.Ptr("eastus")}, nil)
				if err == nil {
					_, err = sp.PollUntilDone(ctx, nil)
				}
			}

			if err != nil {
				t.Error(err)
			}
		})

		wg.Go(func() {
			if _, err := h.ExportState(true); err != nil {
				t.Error(err)
			}
		})
	}

	wg.Wait()
}
