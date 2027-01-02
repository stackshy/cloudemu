// Table results keep the columns a query projects or summarizes, and a facet
// over a column that does not exist is a FacetError rather than a wrong count.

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

func postResourceGraph(t *testing.T, ts *httptest.Server, body string) (*http.Response, map[string]any) {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost,
		ts.URL+"/providers/Microsoft.ResourceGraph/resources?api-version=2021-03-01", bytes.NewBufferString(body))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer x")
	req.Header.Set("Content-Type", "application/json")

	res, err := ts.Client().Do(req)
	require.NoError(t, err)

	t.Cleanup(func() { _ = res.Body.Close() })

	var resp map[string]any
	if res.StatusCode == http.StatusOK {
		require.NoError(t, json.NewDecoder(res.Body).Decode(&resp))
	}

	return res, resp
}

func newResourceGraphServer(t *testing.T) *httptest.Server {
	t.Helper()

	ctx := context.Background()
	cloudP := cloudemu.NewAzure()

	for _, name := range []string{"t1", "t2", "t3"} {
		require.NoError(t, cloudP.BlobStorage.CreateBucket(ctx, name))
	}

	srv := azureserver.New(azureserver.Drivers{
		BlobStorage:       cloudP.BlobStorage,
		ResourceDiscovery: cloudP.ResourceDiscovery,
		SubscriptionID:    "123456789012",
	})
	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)

	return ts
}

func TestResourceGraph_TableKeepsProjectedAliasColumns(t *testing.T) {
	ts := newResourceGraphServer(t)

	_, resp := postResourceGraph(t, ts,
		`{"query":"Resources | where type == 'microsoft.storage/storageaccounts' | project n=name",`+
			`"options":{"resultFormat":"table"}}`)

	table, ok := resp["data"].(map[string]any)
	require.True(t, ok, "table format must answer data as an object")

	cols := table["columns"].([]any)
	require.Len(t, cols, 1, "the projected alias is a column")
	assert.Equal(t, "n", cols[0].(map[string]any)["name"])

	rows := table["rows"].([]any)
	require.Len(t, rows, 3, "one row per matched resource")
	assert.NotEmpty(t, rows[0].([]any)[0], "each row carries the alias value")
}

func TestResourceGraph_TableKeepsSummarizedCountColumn(t *testing.T) {
	ts := newResourceGraphServer(t)

	_, resp := postResourceGraph(t, ts,
		`{"query":"Resources | where type == 'microsoft.storage/storageaccounts' | summarize count()",`+
			`"options":{"resultFormat":"table"}}`)

	table := resp["data"].(map[string]any)

	cols := table["columns"].([]any)
	require.Len(t, cols, 1, "the count is a column")
	assert.Equal(t, "count_", cols[0].(map[string]any)["name"], "Resource Graph names summarize count() column count_")

	rows := table["rows"].([]any)
	require.Len(t, rows, 1)
	assert.Equal(t, float64(3), rows[0].([]any)[0], "the count value is the row's only cell")
}

func TestResourceGraph_FacetOverUnknownColumnIsAnError(t *testing.T) {
	ts := newResourceGraphServer(t)

	res, resp := postResourceGraph(t, ts,
		`{"query":"Resources","facets":[{"expression":"nosuchcolumn"}]}`)

	require.Equal(t, http.StatusOK, res.StatusCode, "Resource Graph answers a facet error inside facets")

	facets := resp["facets"].([]any)
	require.Len(t, facets, 1)

	facet := facets[0].(map[string]any)
	assert.Equal(t, "FacetError", facet["resultType"])
	assert.NotContains(t, facet, "data", "no fabricated null group")
}

func TestResourceGraph_FacetOverKnownColumnWithoutMatchesStillAnswers(t *testing.T) {
	ts := newResourceGraphServer(t)

	res, resp := postResourceGraph(t, ts,
		`{"query":"Resources | where type == 'no/such/type'","facets":[{"expression":"location"}]}`)

	require.Equal(t, http.StatusOK, res.StatusCode)

	facets := resp["facets"].([]any)
	require.Len(t, facets, 1)
	assert.Equal(t, float64(0), facets[0].(map[string]any)["totalRecords"])
}
