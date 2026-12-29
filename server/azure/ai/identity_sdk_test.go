package ai_test

import (
	"context"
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

func TestSDKManagedIdentityProjectsWorkspacesRegistriesEndpoints(t *testing.T) {
	ctx := context.Background()
	cloudP := cloudemu.NewAzure()
	srv := azureserver.New(azureserver.Drivers{
		CognitiveServices: cloudP.AI,
		MachineLearning:   cloudP.AI,
	})
	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)
	ensureRG(t, ts, sub, rg)

	// Project identity.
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

	pp, err := projClient.BeginCreate(ctx, rg, acct, "proj-id", armcognitiveservices.Project{
		Location: to.Ptr("eastus"),
		Identity: &armcognitiveservices.Identity{Type: to.Ptr(armcognitiveservices.ResourceIdentityTypeSystemAssigned)},
	}, nil)
	require.NoError(t, err)
	_, err = pp.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	gotProj, err := projClient.Get(ctx, rg, acct, "proj-id", nil)
	require.NoError(t, err)
	require.NotNil(t, gotProj.Identity)
	assert.Equal(t, armcognitiveservices.ResourceIdentityTypeSystemAssigned, *gotProj.Identity.Type)
	require.NotNil(t, gotProj.Identity.PrincipalID)
	assert.NotEmpty(t, *gotProj.Identity.PrincipalID)
	require.NotNil(t, gotProj.Identity.TenantID)
	assert.NotEmpty(t, *gotProj.Identity.TenantID)

	// Workspace, Registry, OnlineEndpoint identities.
	cf, err := armmachinelearning.NewClientFactory(sub, sdkconfig.AzureCredential(), armClientOptions(ts))
	require.NoError(t, err)

	mlSys := &armmachinelearning.ManagedServiceIdentity{
		Type: to.Ptr(armmachinelearning.ManagedServiceIdentityTypeSystemAssigned),
	}

	wsClient := cf.NewWorkspacesClient()
	wp, err := wsClient.BeginCreateOrUpdate(ctx, rg, "ws-id", armmachinelearning.Workspace{
		Location: to.Ptr("eastus"),
		Identity: mlSys,
	}, nil)
	require.NoError(t, err)
	_, err = wp.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	gotWS, err := wsClient.Get(ctx, rg, "ws-id", nil)
	require.NoError(t, err)
	require.NotNil(t, gotWS.Identity)
	assert.Equal(t, armmachinelearning.ManagedServiceIdentityTypeSystemAssigned, *gotWS.Identity.Type)
	require.NotNil(t, gotWS.Identity.PrincipalID)
	assert.NotEmpty(t, *gotWS.Identity.PrincipalID)
	require.NotNil(t, gotWS.Identity.TenantID)
	assert.NotEmpty(t, *gotWS.Identity.TenantID)

	// PATCH without identity preserves workspace identity.
	wup, err := wsClient.BeginUpdate(ctx, rg, "ws-id", armmachinelearning.WorkspaceUpdateParameters{
		Tags: map[string]*string{"env": to.Ptr("test")},
	}, nil)
	require.NoError(t, err)
	_, err = wup.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	gotWS, err = wsClient.Get(ctx, rg, "ws-id", nil)
	require.NoError(t, err)
	require.NotNil(t, gotWS.Identity)
	assert.NotEmpty(t, *gotWS.Identity.PrincipalID)

	regClient := cf.NewRegistriesClient()
	rp, err := regClient.BeginCreateOrUpdate(ctx, rg, "reg-id", armmachinelearning.Registry{
		Location: to.Ptr("eastus"),
		Identity: mlSys,
	}, nil)
	require.NoError(t, err)
	_, err = rp.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	gotReg, err := regClient.Get(ctx, rg, "reg-id", nil)
	require.NoError(t, err)
	require.NotNil(t, gotReg.Identity)
	assert.Equal(t, armmachinelearning.ManagedServiceIdentityTypeSystemAssigned, *gotReg.Identity.Type)
	require.NotNil(t, gotReg.Identity.PrincipalID)
	assert.NotEmpty(t, *gotReg.Identity.PrincipalID)
	require.NotNil(t, gotReg.Identity.TenantID)
	assert.NotEmpty(t, *gotReg.Identity.TenantID)

	epClient := cf.NewOnlineEndpointsClient()
	ep, err := epClient.BeginCreateOrUpdate(ctx, rg, "ws-id", "ep-id", armmachinelearning.OnlineEndpoint{
		Location: to.Ptr("eastus"),
		Identity: mlSys,
	}, nil)
	require.NoError(t, err)
	_, err = ep.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	gotEP, err := epClient.Get(ctx, rg, "ws-id", "ep-id", nil)
	require.NoError(t, err)
	require.NotNil(t, gotEP.Identity)
	assert.Equal(t, armmachinelearning.ManagedServiceIdentityTypeSystemAssigned, *gotEP.Identity.Type)
	require.NotNil(t, gotEP.Identity.PrincipalID)
	assert.NotEmpty(t, *gotEP.Identity.PrincipalID)
	require.NotNil(t, gotEP.Identity.TenantID)
	assert.NotEmpty(t, *gotEP.Identity.TenantID)
}
