package ai_test

import (
	"context"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/cognitiveservices/armcognitiveservices"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

func TestSDKRaiBlocklistsAndItemsBatchOperations(t *testing.T) {
	ctx := context.Background()
	ts := newCSTLSServer(t)

	accClient := newCSAccountsClientOn(t, ts)
	ap, err := accClient.BeginCreate(ctx, rg, acct, armcognitiveservices.Account{
		Location: to.Ptr("eastus"), Kind: to.Ptr("OpenAI"),
		SKU: &armcognitiveservices.SKU{Name: to.Ptr("S0")},
	}, nil)
	require.NoError(t, err)
	_, err = ap.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	blClient, err := armcognitiveservices.NewRaiBlocklistsClient(sub, sdkconfig.AzureCredential(), armClientOptions(ts))
	require.NoError(t, err)

	itemClient, err := armcognitiveservices.NewRaiBlocklistItemsClient(sub, sdkconfig.AzureCredential(), armClientOptions(ts))
	require.NoError(t, err)

	created, err := blClient.CreateOrUpdate(ctx, rg, acct, "bl-1", armcognitiveservices.RaiBlocklist{
		Tags:       map[string]*string{"team": to.Ptr("trust")},
		Properties: &armcognitiveservices.RaiBlocklistProperties{Description: to.Ptr("custom filter")},
	}, nil)
	require.NoError(t, err)
	require.NotNil(t, created.Properties)
	assert.Equal(t, "custom filter", *created.Properties.Description)

	gotBL, err := blClient.Get(ctx, rg, acct, "bl-1", nil)
	require.NoError(t, err)
	assert.Equal(t, "bl-1", *gotBL.Name)
	assert.Equal(t, "trust", *gotBL.Tags["team"])

	blPage, err := blClient.NewListPager(rg, acct, nil).NextPage(ctx)
	require.NoError(t, err)
	require.Len(t, blPage.Value, 1)

	// Single item create/get.
	_, err = itemClient.CreateOrUpdate(ctx, rg, acct, "bl-1", "i1", armcognitiveservices.RaiBlocklistItem{
		Properties: &armcognitiveservices.RaiBlocklistItemProperties{
			Pattern: to.Ptr("forbidden"),
			IsRegex: to.Ptr(false),
		},
	}, nil)
	require.NoError(t, err)

	gotItem, err := itemClient.Get(ctx, rg, acct, "bl-1", "i1", nil)
	require.NoError(t, err)
	assert.Equal(t, "forbidden", *gotItem.Properties.Pattern)

	// Batch add.
	_, err = itemClient.BatchAdd(ctx, rg, acct, "bl-1", []*armcognitiveservices.RaiBlocklistItemBulkRequest{
		{
			Name: to.Ptr("i2"),
			Properties: &armcognitiveservices.RaiBlocklistItemProperties{
				Pattern: to.Ptr("regex-.*"), IsRegex: to.Ptr(true),
			},
		},
		{
			Name: to.Ptr("i3"),
			Properties: &armcognitiveservices.RaiBlocklistItemProperties{
				Pattern: to.Ptr("plain"), IsRegex: to.Ptr(false),
			},
		},
	}, nil)
	require.NoError(t, err)

	itemPage, err := itemClient.NewListPager(rg, acct, "bl-1", nil).NextPage(ctx)
	require.NoError(t, err)
	assert.Len(t, itemPage.Value, 3)

	// Batch delete.
	_, err = itemClient.BatchDelete(ctx, rg, acct, "bl-1", []string{"i1", "i3"}, nil)
	require.NoError(t, err)

	itemPage, err = itemClient.NewListPager(rg, acct, "bl-1", nil).NextPage(ctx)
	require.NoError(t, err)
	require.Len(t, itemPage.Value, 1)
	assert.Equal(t, "i2", *itemPage.Value[0].Name)

	// Delete remaining item (204 accepted by SDK poller).
	delItem, err := itemClient.BeginDelete(ctx, rg, acct, "bl-1", "i2", nil)
	require.NoError(t, err)
	_, err = delItem.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	// Delete blocklist (204 accepted by SDK poller).
	delBL, err := blClient.BeginDelete(ctx, rg, acct, "bl-1", nil)
	require.NoError(t, err)
	_, err = delBL.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	_, err = blClient.Get(ctx, rg, acct, "bl-1", nil)
	assert.Error(t, err)
}
