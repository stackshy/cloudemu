package databricks_test

import (
	"context"
	"net/http/httptest"
	"testing"

	databricks "github.com/databricks/databricks-sdk-go"
	"github.com/databricks/databricks-sdk-go/apierr"
	"github.com/databricks/databricks-sdk-go/config"
	"github.com/databricks/databricks-sdk-go/service/catalog"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/azure"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
	dbxdriver "github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

// workspacesIn creates one workspace per location and returns their hosts.
func workspacesIn(t *testing.T, cloud *azure.Provider, locations ...string) []string {
	t.Helper()

	hosts := make([]string, 0, len(locations))

	for i, at := range locations {
		ws, err := cloud.Databricks.CreateWorkspace(context.Background(), dbxdriver.WorkspaceConfig{
			Name: "ws" + string(rune('a'+i)), ResourceGroup: "rg", Location: at, ManagedResourceGroupID: "/subscriptions/s/resourceGroups/m",
		})
		require.NoError(t, err)

		hosts = append(hosts, ws.WorkspaceURL)
	}

	return hosts
}

// clientsAt serves cloud and returns an SDK client for each workspace host.
func clientsAt(t *testing.T, cloud *azure.Provider, hosts []string) []*databricks.WorkspaceClient {
	t.Helper()

	ts := httptest.NewServer(azureserver.New(azureserver.Drivers{DatabricksDataPlane: cloud.Databricks}))
	t.Cleanup(ts.Close)

	out := make([]*databricks.WorkspaceClient, 0, len(hosts))

	for _, host := range hosts {
		w, err := databricks.NewWorkspaceClient(&databricks.Config{
			Host: ts.URL, Token: "test-token", Credentials: config.PatCredentials{}, HTTPTransport: workspaceTransport{host: host},
		})
		require.NoError(t, err)

		out = append(out, w)
	}

	return out
}

// restored returns a new cloud with the Databricks state of cloud.
func restored(t *testing.T, cloud *azure.Provider) *azure.Provider {
	t.Helper()

	seg, err := snapshottest.Take(context.Background(), cloud.Databricks, snapshot.Options{})
	require.NoError(t, err)

	fresh := cloudemu.NewAzure()
	require.NoError(t, fresh.Databricks.Restore(context.Background(), seg))

	return fresh
}

// TestCatalogsPerMetastore drives a catalog through three workspaces, before
// and after a restore: the two of one metastore share it, the one of another
// region does not see it.
func TestCatalogsPerMetastore(t *testing.T) {
	ctx := context.Background()
	cloud := cloudemu.NewAzure()
	hosts := workspacesIn(t, cloud, "eastus", "eastus", "westus2")

	made, err := clientsAt(t, cloud, hosts)[0].Catalogs.Create(ctx, catalog.CreateCatalog{Name: "main", Properties: map[string]string{"a": "b"}})
	require.NoError(t, err)

	for name, from := range map[string]*azure.Provider{"live": cloud, "restored": restored(t, cloud)} {
		t.Run(name, func(t *testing.T) {
			ws := clientsAt(t, from, hosts)

			got, err := ws[1].Catalogs.GetByName(ctx, "main")
			require.NoError(t, err)
			require.Equal(t, made, got)

			_, err = ws[2].Catalogs.GetByName(ctx, "main")
			require.ErrorIs(t, err, apierr.ErrNotFound)

			list, err := ws[2].Catalogs.ListAll(ctx, catalog.ListCatalogsRequest{})
			require.NoError(t, err)
			require.Empty(t, list)
		})
	}
}

// TestMetastoreAssignmentWire unassigns and assigns a workspace.
func TestMetastoreAssignmentWire(t *testing.T) {
	ctx := context.Background()
	cloud := cloudemu.NewAzure()
	ws := clientsAt(t, cloud, workspacesIn(t, cloud, "eastus", "eastus"))

	current, err := ws[1].Metastores.Current(ctx)
	require.NoError(t, err)

	summary, err := ws[0].Metastores.Summary(ctx)
	require.NoError(t, err)
	require.Equal(t, summary.MetastoreId, current.MetastoreId)
	require.Equal(t, "azure:eastus:"+summary.MetastoreId, summary.GlobalMetastoreId)

	require.NoError(t, ws[0].Metastores.Unassign(ctx, catalog.UnassignRequest{
		WorkspaceId: current.WorkspaceId, MetastoreId: current.MetastoreId,
	}))

	_, err = ws[1].Metastores.Summary(ctx)
	require.ErrorIs(t, err, apierr.ErrNotFound)

	var apiErr *apierr.APIError

	require.ErrorAs(t, err, &apiErr)
	require.Equal(t, "METASTORE_DOES_NOT_EXIST", apiErr.ErrorCode)
	require.Contains(t, apiErr.Message, "No metastore assigned for the current workspace")

	require.NoError(t, ws[0].Metastores.Assign(ctx, catalog.CreateMetastoreAssignment{
		WorkspaceId: current.WorkspaceId, MetastoreId: current.MetastoreId, DefaultCatalogName: "main",
	}))

	again, err := ws[1].Metastores.Current(ctx)
	require.NoError(t, err)
	require.Equal(t, "main", again.DefaultCatalogName)

	_, err = ws[0].Metastores.Create(ctx, catalog.CreateMetastore{Name: "second"})
	require.ErrorIs(t, err, apierr.ErrBadRequest)
}
