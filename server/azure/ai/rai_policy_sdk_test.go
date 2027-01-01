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

func TestSDKRaiPolicyTagsOmittedModeAndDelete204(t *testing.T) {
	ctx := context.Background()
	ts := newCSTLSServer(t)

	accClient := newCSAccountsClientOn(t, ts)
	poller, err := accClient.BeginCreate(ctx, rg, acct, armcognitiveservices.Account{
		Location: to.Ptr("eastus"), Kind: to.Ptr("OpenAI"),
		SKU: &armcognitiveservices.SKU{Name: to.Ptr("S0")},
	}, nil)
	require.NoError(t, err)
	_, err = poller.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	raiClient, err := armcognitiveservices.NewRaiPoliciesClient(sub, sdkconfig.AzureCredential(), armClientOptions(ts))
	require.NoError(t, err)

	created, err := raiClient.CreateOrUpdate(ctx, rg, acct, "pol-1", armcognitiveservices.RaiPolicy{
		Tags: map[string]*string{"env": to.Ptr("dev"), "team": to.Ptr("ai")},
		Properties: &armcognitiveservices.RaiPolicyProperties{
			BasePolicyName: to.Ptr("Microsoft.Default"),
		},
	}, nil)
	require.NoError(t, err)
	require.NotNil(t, created.Properties)
	assert.Nil(t, created.Properties.Mode, "omitted mode must not be defaulted to Default")
	require.Contains(t, created.Tags, "env")
	assert.Equal(t, "dev", *created.Tags["env"])
	require.Contains(t, created.Tags, "team")
	assert.Equal(t, "ai", *created.Tags["team"])

	got, err := raiClient.Get(ctx, rg, acct, "pol-1", nil)
	require.NoError(t, err)
	require.NotNil(t, got.Properties)
	assert.Nil(t, got.Properties.Mode)
	require.Contains(t, got.Tags, "env")
	assert.Equal(t, "dev", *got.Tags["env"])

	page, err := raiClient.NewListPager(rg, acct, nil).NextPage(ctx)
	require.NoError(t, err)
	require.Len(t, page.Value, 1)
	assert.Nil(t, page.Value[0].Properties.Mode)
	assert.Equal(t, "ai", *page.Value[0].Tags["team"])

	// BeginDelete only accepts 202 or 204 (200 fails the SDK call).
	delPoller, err := raiClient.BeginDelete(ctx, rg, acct, "pol-1", nil)
	require.NoError(t, err)
	_, err = delPoller.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	_, err = raiClient.Get(ctx, rg, acct, "pol-1", nil)
	assert.Error(t, err, "policy must be gone after delete")
}
