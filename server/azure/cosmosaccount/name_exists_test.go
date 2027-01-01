package cosmosaccount_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/cosmos/armcosmos/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSDKCheckNameExists covers HEAD /providers/Microsoft.DocumentDB/
// databaseAccountNames/{name}: the azurerm provider sends it before it creates
// an account, and goes on only when the answer is 404.
func TestSDKCheckNameExists(t *testing.T) {
	ctx := context.Background()
	client, ts := newDatabaseAccountsClientServer(t)

	exists := func(name string) bool {
		t.Helper()

		resp, err := client.CheckNameExists(ctx, name, nil)
		require.NoError(t, err)

		return resp.Success
	}

	assert.False(t, exists("names1"), "the name is free before the create")

	ensureRG(t, ts, "sub-2", "rg-2")
	put, err := http.NewRequestWithContext(ctx, http.MethodPut, ts.URL+"/subscriptions/sub-2/resourceGroups/rg-2"+
		"/providers/Microsoft.DocumentDB/databaseAccounts/names2?api-version=2024-11-15",
		strings.NewReader(`{"location":"eastus","properties":{"databaseAccountOfferType":"Standard"}}`))
	require.NoError(t, err)

	resp, err := ts.Client().Do(put)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.True(t, exists("names2"), "an account of another subscription takes the name")

	poller, err := client.BeginCreateOrUpdate(ctx, "rg-1", "names1", armcosmos.DatabaseAccountCreateUpdateParameters{
		Location: to.Ptr("eastus"),
		Properties: &armcosmos.DatabaseAccountCreateUpdateProperties{
			DatabaseAccountOfferType: to.Ptr("Standard"),
			Locations:                []*armcosmos.Location{{LocationName: to.Ptr("eastus")}},
		},
	}, nil)
	require.NoError(t, err)
	_, err = poller.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	assert.True(t, exists("names1"))
	assert.True(t, exists("NAMES1"), "account names are DNS labels, so case does not matter")

	del, err := client.BeginDelete(ctx, "rg-1", "names1", nil)
	require.NoError(t, err)
	_, err = del.PollUntilDone(ctx, nil)
	require.NoError(t, err)
	assert.False(t, exists("names1"), "a deleted account gives its name back")

	get, err := http.NewRequestWithContext(ctx, http.MethodGet,
		ts.URL+"/providers/Microsoft.DocumentDB/databaseAccountNames/names1?api-version=2024-11-15", http.NoBody)
	require.NoError(t, err)

	resp, err = ts.Client().Do(get)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	assert.Equal(t, http.StatusMethodNotAllowed, resp.StatusCode, "the operation is HEAD only")
}
