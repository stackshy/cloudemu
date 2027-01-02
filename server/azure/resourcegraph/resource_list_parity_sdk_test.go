// Real-SDK regression tests for Azure resource list / Resource Graph parity:
// Redis caches carry their ARM resource id (not host:port), and the hidden
// synthetic VNet anchor created for standalone NSGs and route tables is never
// surfaced in the resource list or Resource Graph.

package resourcegraph_test

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/redis/armredis/v3"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resourcegraph/armresourcegraph"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

func TestSDKResourceListAndGraph_CacheIDAndNoSyntheticVNet(t *testing.T) {
	ctx := context.Background()
	cloudP := cloudemu.NewAzure()

	const (
		sub = "123456789012"
		rg  = "rg1"
	)

	srv := azureserver.New(azureserver.Drivers{
		Cache:             cloudP.Cache,
		Network:           cloudP.VNet,
		ResourceDiscovery: cloudP.ResourceDiscovery,
		SubscriptionID:    sub,
	})
	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)

	ensureRG(t, ts, sub, rg)
	createRedisNSGAndRouteTable(ctx, t, ts, sub, rg)

	wantCacheID := "/subscriptions/" + sub + "/resourceGroups/" + rg + "/providers/Microsoft.Cache/redis/redis12345"

	resClient := newGenericResourcesClient(t, ts)

	t.Run("subscription resource list", func(t *testing.T) {
		items := collectResources(ctx, t, resClient.NewListPager(nil),
			func(p armresources.ClientListResponse) []*armresources.GenericResourceExpanded { return p.Value })
		assertCacheAndNoSyntheticVNet(t, items, wantCacheID)
	})

	t.Run("resource group resource list", func(t *testing.T) {
		items := collectResources(ctx, t, resClient.NewListByResourceGroupPager(rg, nil),
			func(p armresources.ClientListByResourceGroupResponse) []*armresources.GenericResourceExpanded {
				return p.Value
			})
		assertCacheAndNoSyntheticVNet(t, items, wantCacheID)
	})

	t.Run("resource graph query", func(t *testing.T) {
		argClient := newResourceGraphClient(t, ts)
		out, err := argClient.Resources(ctx, armresourcegraph.QueryRequest{
			Subscriptions: []*string{to.Ptr(sub)},
			Query:         to.Ptr("Resources"),
		}, nil)
		require.NoError(t, err)

		data, ok := out.Data.([]any)
		require.True(t, ok, "expected []any data, got %T", out.Data)

		cacheRow := rowByType(t, data, "microsoft.cache/redis")
		assert.Equal(t, wantCacheID, cacheRow["id"])
		assert.Equal(t, rg, cacheRow["resourceGroup"])

		for _, d := range data {
			row, ok := d.(map[string]any)
			require.True(t, ok)
			assert.NotEqual(t, "microsoft.network/virtualnetworks", row["type"],
				"synthetic anchor VNet must not appear in Resource Graph: %+v", row)
		}
	})

	t.Run("virtual network list is empty", func(t *testing.T) {
		assertNoVNetsListed(ctx, t, ts, sub)
	})
}

func TestSDKResourceListAndGraph_RouteTableFirstNoSyntheticVNet(t *testing.T) {
	ctx := context.Background()
	cloudP := cloudemu.NewAzure()

	const (
		sub = "123456789012"
		rg  = "rg1"
	)

	srv := azureserver.New(azureserver.Drivers{
		Network:           cloudP.VNet,
		ResourceDiscovery: cloudP.ResourceDiscovery,
		SubscriptionID:    sub,
	})
	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)

	ensureRG(t, ts, sub, rg)

	rtClient, err := armnetwork.NewRouteTablesClient(sub, sdkconfig.AzureCredential(), armClientOpts(t, ts))
	require.NoError(t, err)

	poller, err := rtClient.BeginCreateOrUpdate(ctx, rg, "rt-only", armnetwork.RouteTable{
		Location: to.Ptr("eastus"),
	}, nil)
	require.NoError(t, err)
	_, err = poller.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: time.Millisecond})
	require.NoError(t, err)

	resClient := newGenericResourcesClient(t, ts)
	items := collectResources(ctx, t, resClient.NewListPager(nil),
		func(p armresources.ClientListResponse) []*armresources.GenericResourceExpanded { return p.Value })

	var foundRT bool

	for _, item := range items {
		require.NotNil(t, item.Type)
		require.NotNil(t, item.Name)
		assert.NotEqual(t, "microsoft.network/virtualnetworks", strings.ToLower(*item.Type))

		if *item.Name == "rt-only" {
			foundRT = true
		}
	}

	assert.True(t, foundRT, "expected route table rt-only in resource list")
	assertNoVNetsListed(ctx, t, ts, sub)
}

func assertNoVNetsListed(ctx context.Context, t *testing.T, ts *httptest.Server, sub string) {
	t.Helper()

	vnetClient, err := armnetwork.NewVirtualNetworksClient(sub, sdkconfig.AzureCredential(), armClientOpts(t, ts))
	require.NoError(t, err)

	pager := vnetClient.NewListAllPager(nil)
	for pager.More() {
		page, err := pager.NextPage(ctx)
		require.NoError(t, err)
		assert.Empty(t, page.Value, "virtual network list must be empty when only synthetic anchors exist")
	}
}

func createRedisNSGAndRouteTable(ctx context.Context, t *testing.T, ts *httptest.Server, sub, rg string) {
	t.Helper()

	opts := armClientOpts(t, ts)
	pollOpts := &runtime.PollUntilDoneOptions{Frequency: time.Millisecond}

	redisClient, err := armredis.NewClient(sub, sdkconfig.AzureCredential(), opts)
	require.NoError(t, err)

	redisPoller, err := redisClient.BeginCreate(ctx, rg, "redis12345", armredis.CreateParameters{
		Location: to.Ptr("uksouth"),
		Properties: &armredis.CreateProperties{
			SKU: &armredis.SKU{
				Name:     to.Ptr(armredis.SKUNameBasic),
				Family:   to.Ptr(armredis.SKUFamilyC),
				Capacity: to.Ptr[int32](0),
			},
		},
	}, nil)
	require.NoError(t, err)
	_, err = redisPoller.PollUntilDone(ctx, pollOpts)
	require.NoError(t, err)

	nsgClient, err := armnetwork.NewSecurityGroupsClient(sub, sdkconfig.AzureCredential(), opts)
	require.NoError(t, err)

	nsgPoller, err := nsgClient.BeginCreateOrUpdate(ctx, rg, "n1", armnetwork.SecurityGroup{
		Location: to.Ptr("eastus"),
	}, nil)
	require.NoError(t, err)
	_, err = nsgPoller.PollUntilDone(ctx, pollOpts)
	require.NoError(t, err)

	rtClient, err := armnetwork.NewRouteTablesClient(sub, sdkconfig.AzureCredential(), opts)
	require.NoError(t, err)

	rtPoller, err := rtClient.BeginCreateOrUpdate(ctx, rg, "rt1", armnetwork.RouteTable{
		Location: to.Ptr("eastus"),
	}, nil)
	require.NoError(t, err)
	_, err = rtPoller.PollUntilDone(ctx, pollOpts)
	require.NoError(t, err)
}

func collectResources[T any](ctx context.Context, t *testing.T, pager *runtime.Pager[T],
	value func(T) []*armresources.GenericResourceExpanded,
) []*armresources.GenericResourceExpanded {
	t.Helper()

	var items []*armresources.GenericResourceExpanded

	for pager.More() {
		page, err := pager.NextPage(ctx)
		require.NoError(t, err)

		items = append(items, value(page)...)
	}

	return items
}

func assertCacheAndNoSyntheticVNet(t *testing.T, items []*armresources.GenericResourceExpanded, wantCacheID string) {
	t.Helper()

	var foundCache, foundNSG, foundRT bool

	for _, item := range items {
		require.NotNil(t, item.ID)
		require.NotNil(t, item.Type)
		require.NotNil(t, item.Name)

		assert.NotEqual(t, "microsoft.network/virtualnetworks", strings.ToLower(*item.Type),
			"synthetic anchor VNet must not appear in resource list: id=%s", *item.ID)

		switch *item.Name {
		case "redis12345":
			foundCache = true
			assert.Equal(t, wantCacheID, *item.ID)
			assert.Equal(t, "Microsoft.Cache/redis", *item.Type)
		case "n1":
			foundNSG = true
		case "rt1":
			foundRT = true
		}
	}

	assert.True(t, foundCache, "expected redis12345 in resource list")
	assert.True(t, foundNSG, "expected NSG n1 in resource list")
	assert.True(t, foundRT, "expected route table rt1 in resource list")
}
