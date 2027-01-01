package monitor_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/monitor/armmonitor"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

const (
	restoredSub   = "00000000-0000-0000-0000-000000000000"
	restoredGroup = "rg-activity"
	restoredVNet  = "/subscriptions/" + restoredSub + "/resourceGroups/" + restoredGroup + "/providers/Microsoft.Network/virtualNetworks/kept"
)

// TestActivityLogAfterRestore writes a resource, restores the provider into a
// fresh one and lists the Activity Log there.
func TestActivityLogAfterRestore(t *testing.T) {
	ctx := context.Background()
	src, dst := cloudemu.NewAzure(config.WithAzureSubscriptions(restoredSub)), cloudemu.NewAzure(config.WithAzureSubscriptions(restoredSub))

	ts := httptest.NewTLSServer(azureserver.NewFromProvider(src))
	t.Cleanup(ts.Close)

	restored := httptest.NewTLSServer(azureserver.NewFromProvider(dst))
	t.Cleanup(restored.Close)

	list := func(ts *httptest.Server) (events []*armmonitor.EventData) {
		c, err := armmonitor.NewActivityLogsClient(restoredSub, sdkconfig.AzureCredential(), sdkconfig.AzureClientOptions(ts.URL, ts.Client()))
		require.NoError(t, err)

		for pager := c.NewListPager("resourceGroupName eq '"+restoredGroup+"'", nil); pager.More(); {
			page, err := pager.NextPage(ctx)
			require.NoError(t, err)

			events = append(events, page.Value...)
		}

		return events
	}

	groups, err := armresources.NewResourceGroupsClient(restoredSub, sdkconfig.AzureCredential(), sdkconfig.AzureClientOptions(ts.URL, ts.Client()))
	require.NoError(t, err)

	_, err = groups.CreateOrUpdate(ctx, restoredGroup, armresources.ResourceGroup{Location: to.Ptr("eastus")}, nil)
	require.NoError(t, err)

	resources, err := armresources.NewClient(restoredSub, sdkconfig.AzureCredential(), sdkconfig.AzureClientOptions(ts.URL, ts.Client()))
	require.NoError(t, err)

	poller, err := resources.BeginCreateOrUpdateByID(ctx, restoredVNet, "2023-09-01", armresources.GenericResource{
		Location:   to.Ptr("eastus"),
		Properties: map[string]any{"addressSpace": map[string]any{"addressPrefixes": []string{"10.0.0.0/16"}}},
	}, nil)
	require.NoError(t, err)

	_, err = poller.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	want := list(ts)
	require.NotEmpty(t, want)

	require.NoError(t, snapshottest.Copy(ctx, src, dst))

	got := list(restored)
	assert.Equal(t, want, got)
	assert.Equal(t, restoredVNet, *got[0].ResourceID)
}
