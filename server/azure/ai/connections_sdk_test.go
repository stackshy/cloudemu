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

func assertConnHTTPStatus(t *testing.T, err error, wantStatus int) {
	t.Helper()

	var respErr *azcore.ResponseError
	require.ErrorAs(t, err, &respErr)
	assert.Equal(t, wantStatus, respErr.StatusCode)
}

func TestSDKAccountAndProjectConnectionsCRUDAndFilters(t *testing.T) {
	ctx := context.Background()
	ts := newCSTLSServer(t)

	accClient := newCSAccountsClientOn(t, ts)
	ap, err := accClient.BeginCreate(ctx, rg, acct, armcognitiveservices.Account{
		Location: to.Ptr("eastus"), Kind: to.Ptr("AIServices"),
		SKU: &armcognitiveservices.SKU{Name: to.Ptr("S0")},
	}, nil)
	require.NoError(t, err)
	_, err = ap.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	projClient, err := armcognitiveservices.NewProjectsClient(sub, sdkconfig.AzureCredential(), armClientOptions(ts))
	require.NoError(t, err)

	pp, err := projClient.BeginCreate(ctx, rg, acct, "proj-1", armcognitiveservices.Project{
		Location: to.Ptr("eastus"),
	}, nil)
	require.NoError(t, err)
	_, err = pp.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	acctConnClient, err := armcognitiveservices.NewAccountConnectionsClient(sub, sdkconfig.AzureCredential(), armClientOptions(ts))
	require.NoError(t, err)

	assertNoConnKey := func(label string, p armcognitiveservices.ConnectionPropertiesV2Classification) {
		t.Helper()

		apiProps, isAPI := p.(*armcognitiveservices.APIKeyAuthConnectionProperties)
		if !isAPI {
			return
		}

		if apiProps.Credentials != nil && apiProps.Credentials.Key != nil {
			t.Fatalf("%s leaked credentials.key", label)
		}
	}

	// Account connection with ApiKey auth.
	createdAcctConn, err := acctConnClient.Create(ctx, rg, acct, "acct-aoai", &armcognitiveservices.AccountConnectionsClientCreateOptions{
		Connection: &armcognitiveservices.ConnectionPropertiesV2BasicResource{
			Properties: &armcognitiveservices.APIKeyAuthConnectionProperties{
				Category:      to.Ptr(armcognitiveservices.ConnectionCategoryAzureOpenAI),
				Target:        to.Ptr("https://aoai.example.com"),
				IsSharedToAll: to.Ptr(true),
				Credentials:   &armcognitiveservices.ConnectionAPIKey{Key: to.Ptr("test-key")},
				Metadata:      map[string]*string{"env": to.Ptr("dev")},
			},
		},
	})
	require.NoError(t, err)
	assertNoConnKey("account connection PUT", createdAcctConn.Properties)

	gotAcctConn, err := acctConnClient.Get(ctx, rg, acct, "acct-aoai", nil)
	require.NoError(t, err)
	apiKeyProps, ok := gotAcctConn.Properties.(*armcognitiveservices.APIKeyAuthConnectionProperties)
	require.True(t, ok, "expected APIKeyAuthConnectionProperties, got %T", gotAcctConn.Properties)
	assert.Equal(t, "https://aoai.example.com", *apiKeyProps.Target)
	assert.Equal(t, armcognitiveservices.ConnectionCategoryAzureOpenAI, *apiKeyProps.Category)
	assertNoConnKey("account connection GET", gotAcctConn.Properties)

	// PATCH account connection target while preserving category/metadata.
	updatedAcctConn, err := acctConnClient.Update(ctx, rg, acct, "acct-aoai", &armcognitiveservices.AccountConnectionsClientUpdateOptions{
		Connection: &armcognitiveservices.ConnectionUpdateContent{
			Properties: &armcognitiveservices.APIKeyAuthConnectionProperties{
				Target: to.Ptr("https://aoai-updated.example.com"),
			},
		},
	})
	require.NoError(t, err)
	assertNoConnKey("account connection PATCH", updatedAcctConn.Properties)

	gotAcctConn, err = acctConnClient.Get(ctx, rg, acct, "acct-aoai", nil)
	require.NoError(t, err)
	apiKeyProps, ok = gotAcctConn.Properties.(*armcognitiveservices.APIKeyAuthConnectionProperties)
	require.True(t, ok)
	assert.Equal(t, "https://aoai-updated.example.com", *apiKeyProps.Target)
	assert.Equal(t, armcognitiveservices.ConnectionCategoryAzureOpenAI, *apiKeyProps.Category)
	require.Contains(t, apiKeyProps.Metadata, "env")
	require.NotNil(t, apiKeyProps.Metadata["env"])
	assert.Equal(t, "dev", *apiKeyProps.Metadata["env"])
	assertNoConnKey("account connection GET after PATCH", gotAcctConn.Properties)

	acctPage, err := acctConnClient.NewListPager(rg, acct, nil).NextPage(ctx)
	require.NoError(t, err)
	require.Len(t, acctPage.Value, 1)
	assertNoConnKey("account connection LIST", acctPage.Value[0].Properties)

	// Project connection with AAD auth.
	projConnClient, err := armcognitiveservices.NewProjectConnectionsClient(sub, sdkconfig.AzureCredential(), armClientOptions(ts))
	require.NoError(t, err)

	_, err = projConnClient.Create(ctx, rg, acct, "proj-1", "proj-search", &armcognitiveservices.ProjectConnectionsClientCreateOptions{
		Connection: &armcognitiveservices.ConnectionPropertiesV2BasicResource{
			Properties: &armcognitiveservices.AADAuthTypeConnectionProperties{
				Category: to.Ptr(armcognitiveservices.ConnectionCategoryCognitiveSearch),
				Target:   to.Ptr("https://search.example.com"),
			},
		},
	})
	require.NoError(t, err)

	gotProjConn, err := projConnClient.Get(ctx, rg, acct, "proj-1", "proj-search", nil)
	require.NoError(t, err)
	aadProps, ok := gotProjConn.Properties.(*armcognitiveservices.AADAuthTypeConnectionProperties)
	require.True(t, ok, "expected AADAuthTypeConnectionProperties, got %T", gotProjConn.Properties)
	assert.Equal(t, "https://search.example.com", *aadProps.Target)

	// PATCH project connection.
	updatedProjConn, err := projConnClient.Update(ctx, rg, acct, "proj-1", "proj-search", &armcognitiveservices.ProjectConnectionsClientUpdateOptions{
		Connection: &armcognitiveservices.ConnectionUpdateContent{
			Properties: &armcognitiveservices.AADAuthTypeConnectionProperties{
				Target: to.Ptr("https://search-v2.example.com"),
			},
		},
	})
	require.NoError(t, err)
	aadProps, ok = updatedProjConn.Properties.(*armcognitiveservices.AADAuthTypeConnectionProperties)
	require.True(t, ok, "expected AADAuthTypeConnectionProperties after PATCH, got %T", updatedProjConn.Properties)
	assert.Equal(t, "https://search-v2.example.com", *aadProps.Target)
	assert.Equal(t, armcognitiveservices.ConnectionCategoryCognitiveSearch, *aadProps.Category)

	// List with includeAll=true returns both project connection and shared account connection.
	projPageAll, err := projConnClient.NewListPager(rg, acct, "proj-1", &armcognitiveservices.ProjectConnectionsClientListOptions{
		IncludeAll: to.Ptr(true),
	}).NextPage(ctx)
	require.NoError(t, err)
	assert.Len(t, projPageAll.Value, 2)

	for _, item := range projPageAll.Value {
		assertNoConnKey("project connection LIST includeAll", item.Properties)
	}

	// Delete both (204 accepted by SDK), and verify deleting missing connections returns 204.
	_, err = projConnClient.Delete(ctx, rg, acct, "proj-1", "proj-search", nil)
	require.NoError(t, err)
	_, err = projConnClient.Delete(ctx, rg, acct, "proj-1", "proj-search", nil)
	require.NoError(t, err)
	_, err = projConnClient.Get(ctx, rg, acct, "proj-1", "proj-search", nil)
	assertConnHTTPStatus(t, err, http.StatusNotFound)

	_, err = acctConnClient.Delete(ctx, rg, acct, "acct-aoai", nil)
	require.NoError(t, err)
	_, err = acctConnClient.Delete(ctx, rg, acct, "acct-aoai", nil)
	require.NoError(t, err)
	_, err = acctConnClient.Get(ctx, rg, acct, "acct-aoai", nil)
	assertConnHTTPStatus(t, err, http.StatusNotFound)
}
