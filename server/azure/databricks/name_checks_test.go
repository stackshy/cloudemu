package databricks_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/databricks/databricks-sdk-go/apierr"
	"github.com/databricks/databricks-sdk-go/service/sql"
	"github.com/databricks/databricks-sdk-go/service/workspace"
	"github.com/stretchr/testify/require"
)

func requireAPIError(t *testing.T, err error, status int, code string) {
	t.Helper()

	var apiErr *apierr.APIError
	require.ErrorAs(t, err, &apiErr)
	require.Equal(t, code, apiErr.ErrorCode)
	require.Equal(t, status, apiErr.StatusCode)
}

func TestSDKWarehouseAndScopeNames(t *testing.T) {
	ctx := context.Background()
	w := newWorkspace(t)

	_, err := w.Warehouses.Create(ctx, sql.CreateWarehouseRequest{Name: "wh", ClusterSize: "Small"})
	require.NoError(t, err)

	_, err = w.Warehouses.Create(ctx, sql.CreateWarehouseRequest{Name: "wh", ClusterSize: "Small"})
	requireAPIError(t, err, http.StatusConflict, "RESOURCE_ALREADY_EXISTS")

	_, err = w.Warehouses.Create(ctx, sql.CreateWarehouseRequest{Name: "other", ClusterSize: "Tiny"})
	requireAPIError(t, err, http.StatusBadRequest, "INVALID_PARAMETER_VALUE")

	list, err := w.Warehouses.ListAll(ctx, sql.ListWarehousesRequest{})
	require.NoError(t, err)
	require.Len(t, list, 1)

	err = w.Secrets.CreateScope(ctx, workspace.CreateScope{Scope: "bad name"})
	requireAPIError(t, err, http.StatusBadRequest, "INVALID_PARAMETER_VALUE")

	require.NoError(t, w.Secrets.CreateScope(ctx, workspace.CreateScope{Scope: "good-name"}))
}
