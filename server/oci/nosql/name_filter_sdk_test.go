package nosql_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sort"
	"testing"

	"github.com/oracle/oci-go-sdk/v65/common"
	ocisdk "github.com/oracle/oci-go-sdk/v65/nosql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

func sdkTableNames(t *testing.T, c ocisdk.NosqlClient, name string) []string {
	t.Helper()

	list, err := c.ListTables(context.Background(), ocisdk.ListTablesRequest{
		CompartmentId: common.String(compartmentA),
		Name:          common.String(name),
	})
	require.NoError(t, err)

	names := make([]string, 0, len(list.Items))
	for _, item := range list.Items {
		names = append(names, *item.Name)
	}
	sort.Strings(names)

	return names
}

func sdkIndexNames(t *testing.T, c ocisdk.NosqlClient, name string) []string {
	t.Helper()

	list, err := c.ListIndexes(context.Background(), ocisdk.ListIndexesRequest{
		TableNameOrId: common.String("users"),
		CompartmentId: common.String(compartmentA),
		Name:          common.String(name),
	})
	require.NoError(t, err)

	names := make([]string, 0, len(list.Items))
	for _, item := range list.Items {
		names = append(names, *item.Name)
	}
	sort.Strings(names)

	return names
}

// TestListNameFilterWildcardsSDK drives the NoSQL name filter with the real
// SDK. user* and idx* used to return no rows.
func TestListNameFilterWildcardsSDK(t *testing.T) {
	h, _ := newHandler(t)

	for _, name := range []string{"users", "orders", "user_logs"} {
		rec := do(t, h, http.MethodPost, "/20190828/tables", map[string]any{
			"compartmentId": compartmentA,
			"name":          name,
			"ddlStatement":  "CREATE TABLE " + name + " (id INTEGER, a STRING, PRIMARY KEY(id))",
			"tableLimits": map[string]any{
				"maxReadUnits": 50, "maxWriteUnits": 50, "maxStorageInGBs": 1, "capacityMode": "PROVISIONED",
			},
		})
		require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	}

	for _, name := range []string{"idx_a", "by_id"} {
		column := "a"
		if name == "by_id" {
			column = "id"
		}
		rec := do(t, h, http.MethodPost, "/20190828/tables/users/indexes", map[string]any{
			"name": name, "compartmentId": compartmentA, "keys": []map[string]any{{"columnName": column}},
		})
		require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	}

	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)

	cfg, err := sdkconfig.OCI()
	require.NoError(t, err)

	c, err := ocisdk.NewNosqlClientWithConfigurationProvider(cfg)
	require.NoError(t, err)
	c.Host = ts.URL

	assert.Equal(t, []string{"user_logs", "users"}, sdkTableNames(t, c, "user*"))
	assert.Equal(t, []string{"users"}, sdkTableNames(t, c, "users"))
	assert.Empty(t, sdkTableNames(t, c, "zzz*"))

	assert.Equal(t, []string{"idx_a"}, sdkIndexNames(t, c, "idx*"))
	assert.Equal(t, []string{"by_id", "idx_a"}, sdkIndexNames(t, c, "[bi]*"))

	_, err = c.ListTables(context.Background(), ocisdk.ListTablesRequest{
		CompartmentId: common.String(compartmentA),
		Name:          common.String("[a"),
	})
	require.Error(t, err)
	refused, ok := common.IsServiceError(err)
	require.True(t, ok, "%v", err)
	assert.Equal(t, http.StatusBadRequest, refused.GetHTTPStatusCode())
	assert.Equal(t, "InvalidParameter", refused.GetCode())
}
