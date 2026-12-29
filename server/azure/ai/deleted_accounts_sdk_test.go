package ai_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/cognitiveservices/armcognitiveservices"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

func assertHTTPStatus(t *testing.T, err error, wantStatus int) {
	t.Helper()

	var respErr *azcore.ResponseError
	require.ErrorAs(t, err, &respErr)
	assert.Equal(t, wantStatus, respErr.StatusCode)
}

func TestSDKDeletedAccountsListGetRestorePurge(t *testing.T) {
	ctx := context.Background()
	ts := newCSTLSServer(t)

	accClient := newCSAccountsClientOn(t, ts)
	delClient, err := armcognitiveservices.NewDeletedAccountsClient(sub, sdkconfig.AzureCredential(), armClientOptions(ts))
	require.NoError(t, err)

	// Create and soft-delete.
	cp, err := accClient.BeginCreate(ctx, rg, acct, armcognitiveservices.Account{
		Location: to.Ptr("eastus"), Kind: to.Ptr("AIServices"),
		SKU:  &armcognitiveservices.SKU{Name: to.Ptr("S0")},
		Tags: map[string]*string{"env": to.Ptr("prod")},
	}, nil)
	require.NoError(t, err)
	_, err = cp.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	dp, err := accClient.BeginDelete(ctx, rg, acct, nil)
	require.NoError(t, err)
	_, err = dp.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	// Live GET is 404, deleted GET and List return the soft-deleted account.
	_, err = accClient.Get(ctx, rg, acct, nil)
	assertHTTPStatus(t, err, http.StatusNotFound)

	gotDel, err := delClient.Get(ctx, "eastus", rg, acct, nil)
	require.NoError(t, err)
	require.NotNil(t, gotDel.ID)
	assert.Contains(t, *gotDel.ID, "/deletedAccounts/")
	require.NotNil(t, gotDel.Properties)
	require.NotNil(t, gotDel.Properties.DeletionDate)
	assert.NotEmpty(t, *gotDel.Properties.DeletionDate)
	require.NotNil(t, gotDel.Properties.ScheduledPurgeDate)
	assert.NotEmpty(t, *gotDel.Properties.ScheduledPurgeDate)

	page, err := delClient.NewListPager(nil).NextPage(ctx)
	require.NoError(t, err)
	require.Len(t, page.Value, 1)
	assert.Equal(t, acct, *page.Value[0].Name)

	// Restore via PUT with properties.restore=true (and repeat idempotently).
	rp, err := accClient.BeginCreate(ctx, rg, acct, armcognitiveservices.Account{
		Location:   to.Ptr("eastus"),
		Properties: &armcognitiveservices.AccountProperties{Restore: to.Ptr(true)},
	}, nil)
	require.NoError(t, err)
	_, err = rp.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	rpRepeat, err := accClient.BeginCreate(ctx, rg, acct, armcognitiveservices.Account{
		Location:   to.Ptr("eastus"),
		Properties: &armcognitiveservices.AccountProperties{Restore: to.Ptr(true)},
	}, nil)
	require.NoError(t, err)
	_, err = rpRepeat.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	restored, err := accClient.Get(ctx, rg, acct, nil)
	require.NoError(t, err)
	require.Contains(t, restored.Tags, "env")
	assert.Equal(t, "prod", *restored.Tags["env"])

	// Delete again and purge via DeletedAccountsClient (including idempotent repeat).
	dp2, err := accClient.BeginDelete(ctx, rg, acct, nil)
	require.NoError(t, err)
	_, err = dp2.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	pp, err := delClient.BeginPurge(ctx, "eastus", rg, acct, nil)
	require.NoError(t, err)
	_, err = pp.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	ppRepeat, err := delClient.BeginPurge(ctx, "eastus", rg, acct, nil)
	require.NoError(t, err)
	_, err = ppRepeat.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	_, err = delClient.Get(ctx, "eastus", rg, acct, nil)
	assertHTTPStatus(t, err, http.StatusNotFound)

	// Recreating the same account name succeeds after purge.
	cp2, err := accClient.BeginCreate(ctx, rg, acct, armcognitiveservices.Account{
		Location: to.Ptr("eastus"), Kind: to.Ptr("AIServices"),
		SKU: &armcognitiveservices.SKU{Name: to.Ptr("S0")},
	}, nil)
	require.NoError(t, err)
	_, err = cp2.PollUntilDone(ctx, nil)
	require.NoError(t, err)
}
