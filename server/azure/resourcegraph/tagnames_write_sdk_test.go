package resourcegraph_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
	dbxdriver "github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

func statusOf(t *testing.T, err error) int {
	t.Helper()

	var re *azcore.ResponseError
	require.True(t, errors.As(err, &re), "err = %v", err)

	return re.StatusCode
}

// TestSDKPredefinedTags drives Tags Create Or Update / Create Or Update Value /
// Delete / Delete Value through armresources.TagsClient.
func TestSDKPredefinedTags(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAzure()

	_, err := p.Databricks.CreateWorkspace(ctx, dbxdriver.WorkspaceConfig{
		Name: "ws-a", ResourceGroup: "rg1", Location: "eastus", SKUName: "premium",
		ManagedResourceGroupID: "/subscriptions/123456789012/resourceGroups/m-ws-a", Tags: map[string]string{"used": "yes"},
	})
	require.NoError(t, err)

	ts := httptest.NewTLSServer(azureserver.New(azureserver.Drivers{
		Databricks: p.Databricks, ResourceDiscovery: p.ResourceDiscovery, SubscriptionID: "123456789012",
		PredefinedTags: p.PredefinedTags,
	}))
	t.Cleanup(ts.Close)

	client, err := armresources.NewTagsClient("123456789012", sdkconfig.AzureCredential(), &arm.ClientOptions{ClientOptions: azcore.ClientOptions{
		Cloud: cloud.Configuration{Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
			cloud.ResourceManager: {Endpoint: ts.URL, Audience: "https://management.azure.com"},
		}},
		Transport: ts.Client(),
		Retry:     policy.RetryOptions{MaxRetries: -1},
	}})
	require.NoError(t, err)

	created, err := client.CreateOrUpdate(ctx, "costcenter", nil)
	require.NoError(t, err)
	assert.Equal(t, "costcenter", *created.TagName)
	assert.Equal(t, int32(0), *created.Count.Value)

	_, err = client.CreateOrUpdate(ctx, "costcenter", nil)
	require.NoError(t, err, "an existing name answers 200")

	_, err = client.CreateOrUpdate(ctx, "microsoft-thing", nil)
	assert.Equal(t, http.StatusBadRequest, statusOf(t, err), "reserved prefix")

	value, err := client.CreateOrUpdateValue(ctx, "costcenter", "1001", nil)
	require.NoError(t, err)
	assert.Equal(t, "/subscriptions/123456789012/tagNames/costcenter/tagValues/1001", *value.ID)

	listed := map[string][]string{}

	pager := client.NewListPager(nil)
	for pager.More() {
		page, perr := pager.NextPage(ctx)
		require.NoError(t, perr)

		for _, d := range page.Value {
			for _, v := range d.Values {
				listed[*d.TagName] = append(listed[*d.TagName], *v.TagValue)
			}
		}
	}

	assert.Equal(t, []string{"1001"}, listed["costcenter"], "predefined names and values are listed unused")
	assert.Equal(t, []string{"yes"}, listed["used"])

	_, err = client.Delete(ctx, "costcenter", nil)
	assert.Equal(t, http.StatusConflict, statusOf(t, err), "a name with values cannot be deleted")

	_, err = client.DeleteValue(ctx, "costcenter", "1001", nil)
	require.NoError(t, err)

	_, err = client.Delete(ctx, "costcenter", nil)
	require.NoError(t, err)

	_, err = client.Delete(ctx, "costcenter", nil)
	require.NoError(t, err, "deleting a missing name answers 204")

	_, err = client.CreateOrUpdate(ctx, "used", nil)
	require.NoError(t, err)

	_, err = client.Delete(ctx, "used", nil)
	assert.Equal(t, http.StatusConflict, statusOf(t, err), "a name in use cannot be deleted")
}
