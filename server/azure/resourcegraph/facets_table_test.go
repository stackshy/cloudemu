// Facets and the table result format: a query with facets answers one facet
// per request with a count per value, and resultFormat "table" answers data as
// columns and rows.

package resourcegraph_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

func TestResourceGraph_FacetsAndTableFormat(t *testing.T) {
	ctx := context.Background()
	cloudP := cloudemu.NewAzure()

	for _, name := range []string{"f1", "f2", "f3"} {
		require.NoError(t, cloudP.BlobStorage.CreateBucket(ctx, name))
	}

	srv := azureserver.New(azureserver.Drivers{
		BlobStorage:       cloudP.BlobStorage,
		ResourceDiscovery: cloudP.ResourceDiscovery,
		SubscriptionID:    "123456789012",
	})
	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)

	body := `{"query":"Resources | where type == 'microsoft.storage/storageaccounts'",` +
		`"facets":[{"expression":"type"}],"options":{"resultFormat":"table"}}`

	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		ts.URL+"/providers/Microsoft.ResourceGraph/resources?api-version=2021-03-01", bytes.NewBufferString(body))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer x")
	req.Header.Set("Content-Type", "application/json")

	res, err := ts.Client().Do(req)
	require.NoError(t, err)

	t.Cleanup(func() { _ = res.Body.Close() })

	var resp map[string]any
	require.NoError(t, json.NewDecoder(res.Body).Decode(&resp))

	facets, ok := resp["facets"].([]any)
	require.True(t, ok, "facets must be an array")
	require.Len(t, facets, 1, "one facet per request")

	facet := facets[0].(map[string]any)
	assert.Equal(t, "type", facet["expression"])

	data := facet["data"].([]any)
	require.Len(t, data, 1, "one distinct type")
	assert.Equal(t, float64(3), data[0].(map[string]any)["count"], "facet counts every matched row")

	table, ok := resp["data"].(map[string]any)
	require.True(t, ok, "table format must answer data as an object")

	cols := table["columns"].([]any)
	assert.NotEmpty(t, cols, "table format lists columns")

	rows := table["rows"].([]any)
	assert.Len(t, rows, 3, "table format has one row per resource")

	// Each row must carry a value for every declared column, and the type
	// column must hold the storage account type rather than an empty cell.
	names := make([]string, 0, len(cols))
	typeIdx := -1

	for i, c := range cols {
		col := c.(map[string]any)
		names = append(names, col["name"].(string))

		if col["name"] == "type" {
			typeIdx = i
		}
	}

	require.GreaterOrEqual(t, typeIdx, 0, "columns must include type, got %v", names)

	for _, r := range rows {
		vals := r.([]any)
		require.Len(t, vals, len(cols), "row width must match the column list")
		assert.Equal(t, "microsoft.storage/storageaccounts", vals[typeIdx])
	}
}

func TestResourceGraph_FacetUnknownColumnAndOptions(t *testing.T) {
	ctx := context.Background()
	cloudP := cloudemu.NewAzure()
	require.NoError(t, cloudP.BlobStorage.CreateBucket(ctx, "f1"))

	srv := azureserver.New(azureserver.Drivers{
		BlobStorage:       cloudP.BlobStorage,
		ResourceDiscovery: cloudP.ResourceDiscovery,
		SubscriptionID:    "123456789012",
	})
	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)

	post := func(body string) (int, map[string]any) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost,
			ts.URL+"/providers/Microsoft.ResourceGraph/resources?api-version=2021-03-01", bytes.NewBufferString(body))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer x")
		req.Header.Set("Content-Type", "application/json")

		res, err := ts.Client().Do(req)
		require.NoError(t, err)

		t.Cleanup(func() { _ = res.Body.Close() })

		var resp map[string]any
		require.NoError(t, json.NewDecoder(res.Body).Decode(&resp))

		return res.StatusCode, resp
	}

	// An expression naming no column is a FacetError, not a fabricated null group.
	status, resp := post(`{"query":"Resources","facets":[{"expression":"nonExistingColumn"}]}`)
	require.Equal(t, http.StatusOK, status)

	facet := resp["facets"].([]any)[0].(map[string]any)
	assert.Equal(t, "FacetError", facet["resultType"])

	// Options the facet cannot honour are rejected rather than silently ignored.
	status, _ = post(`{"query":"Resources","facets":[{"expression":"type","options":{"$top":0}}]}`)
	assert.Equal(t, http.StatusBadRequest, status, "$top outside 1..1000 is rejected")

	status, _ = post(`{"query":"Resources","facets":[{"expression":"type","options":{"sortBy":"count"}}]}`)
	assert.Equal(t, http.StatusBadRequest, status, "sortBy is rejected")
}
