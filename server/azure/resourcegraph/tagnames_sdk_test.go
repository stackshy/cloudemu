package resourcegraph_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
	dbxdriver "github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

// TestSDKTagsList drives the subscription tag listing through armresources
// TagsClient: names merge case-insensitively across resources and groups, and
// every name carries its total and per-value counts.
func TestSDKTagsList(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAzure()

	for name, tags := range map[string]map[string]string{
		"ws-a": {"env": "prod", "team": "x"},
		"ws-b": {"Env": "dev"},
		"ws-c": {"env": "prod"},
	} {
		_, err := p.Databricks.CreateWorkspace(ctx, dbxdriver.WorkspaceConfig{
			Name: name, ResourceGroup: "rg1", Location: "eastus", SKUName: "premium",
			ManagedResourceGroupID: "/subscriptions/123456789012/resourceGroups/m-" + name, Tags: tags,
		})
		require.NoError(t, err)
	}

	_, err := p.Databricks.CreateWorkspace(ctx, dbxdriver.WorkspaceConfig{
		Name: "ws-elsewhere", ResourceGroup: "rg9", Location: "eastus", SKUName: "premium", Subscription: "999999999999",
		ManagedResourceGroupID: "/subscriptions/999999999999/resourceGroups/m-x", Tags: map[string]string{"foreign": "1"},
	})
	require.NoError(t, err)

	ts := httptest.NewTLSServer(azureserver.New(azureserver.Drivers{
		Databricks: p.Databricks, ResourceDiscovery: p.ResourceDiscovery, SubscriptionID: "123456789012",
	}))
	t.Cleanup(ts.Close)

	rgs := newResourceGroupsClient(t, ts)
	_, err = rgs.CreateOrUpdate(ctx, "rg1", armresources.ResourceGroup{
		Location: to.Ptr("eastus"), Tags: map[string]*string{"env": to.Ptr("prod"), "owner": to.Ptr("me")},
	}, nil)
	require.NoError(t, err)

	opts := &arm.ClientOptions{ClientOptions: azcore.ClientOptions{
		Cloud: cloud.Configuration{Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
			cloud.ResourceManager: {Endpoint: ts.URL, Audience: "https://management.azure.com"},
		}},
		Transport: ts.Client(),
		Retry:     policy.RetryOptions{MaxRetries: -1},
	}}

	client, err := armresources.NewTagsClient("123456789012", sdkconfig.AzureCredential(), opts)
	require.NoError(t, err)

	counts := map[string]int32{}
	valueCounts := map[string]int32{}

	pager := client.NewListPager(nil)
	for pager.More() {
		page, perr := pager.NextPage(ctx)
		require.NoError(t, perr)

		for _, d := range page.Value {
			counts[*d.TagName] = *d.Count.Value

			assert.Equal(t, "Total", *d.Count.Type)
			assert.Equal(t, "/subscriptions/123456789012/tagNames/"+*d.TagName, *d.ID)

			for _, v := range d.Values {
				valueCounts[*d.TagName+"="+*v.TagValue] = *v.Count.Value
			}
		}
	}

	assert.NotContains(t, counts, "foreign", "a resource of another subscription is not counted")
	assert.Equal(t, map[string]int32{"env": 4, "team": 1, "owner": 1}, counts)
	assert.Equal(t, int32(3), valueCounts["env=prod"])
	assert.Equal(t, int32(1), valueCounts["env=dev"])
	assert.Equal(t, int32(1), valueCounts["owner=me"])
}
