package ai_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/cognitiveservices/armcognitiveservices"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/machinelearning/armmachinelearning/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

func TestSDKAccountAndWorkspacePatchReplacesTags(t *testing.T) {
	ctx := context.Background()
	cloudP := cloudemu.NewAzure()
	srv := azureserver.New(azureserver.Drivers{
		CognitiveServices: cloudP.AI,
		MachineLearning:   cloudP.AI,
	})
	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)
	ensureRG(t, ts, sub, rg)

	accClient := newCSAccountsClientOn(t, ts)
	poller, err := accClient.BeginCreate(ctx, rg, acct, armcognitiveservices.Account{
		Location: to.Ptr("eastus"), Kind: to.Ptr("AIServices"),
		SKU:  &armcognitiveservices.SKU{Name: to.Ptr("S0")},
		Tags: map[string]*string{"a": to.Ptr("1"), "b": to.Ptr("2")},
	}, nil)
	require.NoError(t, err)
	_, err = poller.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	upAcct, err := accClient.BeginUpdate(ctx, rg, acct, armcognitiveservices.Account{
		Tags: map[string]*string{"b": to.Ptr("3"), "c": to.Ptr("4")},
	}, nil)
	require.NoError(t, err)
	_, err = upAcct.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	gotAcct, err := accClient.Get(ctx, rg, acct, nil)
	require.NoError(t, err)
	assert.NotContains(t, gotAcct.Tags, "a", "removed tag must be dropped on PATCH")
	require.Contains(t, gotAcct.Tags, "b")
	assert.Equal(t, "3", *gotAcct.Tags["b"])
	require.Contains(t, gotAcct.Tags, "c")
	assert.Equal(t, "4", *gotAcct.Tags["c"])

	cf, err := armmachinelearning.NewClientFactory(sub, sdkconfig.AzureCredential(), armClientOptions(ts))
	require.NoError(t, err)

	wsClient := cf.NewWorkspacesClient()
	wsPoller, err := wsClient.BeginCreateOrUpdate(ctx, rg, "ws-tags", armmachinelearning.Workspace{
		Location: to.Ptr("eastus"),
		Tags:     map[string]*string{"a": to.Ptr("1"), "b": to.Ptr("2")},
	}, nil)
	require.NoError(t, err)
	_, err = wsPoller.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	upWS, err := wsClient.BeginUpdate(ctx, rg, "ws-tags", armmachinelearning.WorkspaceUpdateParameters{
		Tags: map[string]*string{"b": to.Ptr("3"), "c": to.Ptr("4")},
	}, nil)
	require.NoError(t, err)
	_, err = upWS.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	gotWS, err := wsClient.Get(ctx, rg, "ws-tags", nil)
	require.NoError(t, err)
	assert.NotContains(t, gotWS.Tags, "a", "removed workspace tag must be dropped on PATCH")
	require.Contains(t, gotWS.Tags, "b")
	assert.Equal(t, "3", *gotWS.Tags["b"])
	require.Contains(t, gotWS.Tags, "c")
	assert.Equal(t, "4", *gotWS.Tags["c"])
}

func TestDeploymentStringSKUCapacity(t *testing.T) {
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

	depURL := sdkconfig.WithAPIVersion(ts.URL+base()+"/"+acct+"/deployments/gpt4o", "2025-06-01")
	reqBody := `{"sku":{"name":"Standard","capacity":"10"},` +
		`"properties":{"model":{"name":"gpt-4o","version":"2024-08-06","format":"OpenAI"}}}`

	req, err := http.NewRequestWithContext(ctx, http.MethodPut, depURL, bytes.NewBufferString(reqBody))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")

	resp, err := ts.Client().Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	require.Equal(t, http.StatusOK, resp.StatusCode)

	depClient := newCSDeploymentsClient(t, ts)
	got, err := depClient.Get(ctx, rg, acct, "gpt4o", nil)
	require.NoError(t, err)
	require.NotNil(t, got.SKU)
	require.NotNil(t, got.SKU.Capacity)
	assert.Equal(t, int32(10), *got.SKU.Capacity)

	badBody := `{"sku":{"name":"Standard","capacity":"abc"},` +
		`"properties":{"model":{"name":"gpt-4o","version":"2024-08-06","format":"OpenAI"}}}`
	badReq, err := http.NewRequestWithContext(ctx, http.MethodPut, depURL, bytes.NewBufferString(badBody))
	require.NoError(t, err)
	badReq.Header.Set("Content-Type", "application/json")

	badResp, err := ts.Client().Do(badReq)
	require.NoError(t, err)
	defer badResp.Body.Close()

	assert.Equal(t, http.StatusBadRequest, badResp.StatusCode)
}
