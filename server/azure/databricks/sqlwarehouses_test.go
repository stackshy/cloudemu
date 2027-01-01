package databricks_test

import (
	"context"
	"testing"

	databricks "github.com/databricks/databricks-sdk-go"
	"github.com/databricks/databricks-sdk-go/service/sql"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	dbxdriver "github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

func TestSDKSQLWarehousesSurviveRestorePerWorkspace(t *testing.T) {
	var id string

	restored, _ := checkSurvivesRestore(t, func(ctx context.Context, w *databricks.WorkspaceClient) error {
		wait, err := w.Warehouses.Create(ctx, sql.CreateWarehouseRequest{
			Name: "wh", ClusterSize: "Small", AutoStopMins: 30, MaxNumClusters: 2, MinNumClusters: 1, EnablePhoton: true,
			Tags: &sql.EndpointTags{CustomTags: []sql.EndpointTagPair{{Key: "env", Value: "dev"}}},
		})
		if err != nil {
			return err
		}

		id = wait.Id
		_, err = w.Warehouses.Stop(ctx, sql.StopRequest{Id: id})

		return err
	}, func(ctx context.Context, w *databricks.WorkspaceClient) ([]any, error) {
		list, err := w.Warehouses.ListAll(ctx, sql.ListWarehousesRequest{})

		return []any{list}, err
	})

	next, err := restored.Warehouses.Create(context.Background(), sql.CreateWarehouseRequest{Name: "next", ClusterSize: "Small"})
	require.NoError(t, err)
	require.NotEqual(t, id, next.Id)
}

// TestSDKSQLWarehouseConnection checks the connection details. Without them
// Terraform plans odbc_params as unknown forever.
func TestSDKSQLWarehouseConnection(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAzure()

	ws, err := p.Databricks.CreateWorkspace(ctx, dbxdriver.WorkspaceConfig{
		Name: "one", ResourceGroup: "rg", Location: "eastus", ManagedResourceGroupID: "/subscriptions/s/resourceGroups/m",
	})
	require.NoError(t, err)

	// The default workspace has no host of its own.
	for _, host := range []string{ws.WorkspaceURL, ""} {
		w := workspaceClient(t, p, host)

		made, err := w.Warehouses.Create(ctx, sql.CreateWarehouseRequest{Name: "wh"})
		require.NoError(t, err)

		got, err := w.Warehouses.GetById(ctx, made.Id)
		require.NoError(t, err)

		path := "/sql/1.0/warehouses/" + made.Id
		require.NotNil(t, got.OdbcParams)
		require.Equal(t, host, got.OdbcParams.Hostname)
		require.Equal(t, path, got.OdbcParams.Path)
		require.Equal(t, 443, got.OdbcParams.Port)
		require.Equal(t, "https", got.OdbcParams.Protocol)

		jdbc := ""
		if host != "" {
			jdbc = "jdbc:spark://" + host + ":443/default;transportMode=http;ssl=1;AuthMech=3;httpPath=" + path + ";"
		}

		require.Equal(t, jdbc, got.JdbcUrl)
	}
}
