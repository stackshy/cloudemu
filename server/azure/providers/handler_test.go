// Real-SDK round-trip tests for the Azure resource-providers endpoints. The
// live azure-sdk-for-go armresources ProvidersClient drives List, Get, Register
// and Unregister end-to-end, proving the wire shapes satisfy the SDK's
// marshalling and that register/unregister flip the reported RegistrationState.

package providers_test

import (
	"context"
	"net/http/httptest"
	"slices"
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
)

const subID = "00000000-0000-0000-0000-000000000000"

func newClient(t *testing.T) *armresources.ProvidersClient {
	t.Helper()

	ts := httptest.NewTLSServer(azureserver.New(azureserver.Drivers{
		SubscriptionID: subID, RPRegistration: cloudemu.NewAzure().RPRegistration,
	}))
	t.Cleanup(ts.Close)

	opts := &arm.ClientOptions{ClientOptions: azcore.ClientOptions{
		Cloud: cloud.Configuration{Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
			cloud.ResourceManager: {Endpoint: ts.URL, Audience: "https://management.azure.com"},
		}},
		Transport: ts.Client(),
		Retry:     policy.RetryOptions{MaxRetries: -1},
	}}

	c, err := armresources.NewProvidersClient(subID, sdkconfig.AzureCredential(), opts)
	require.NoError(t, err)

	return c
}

func TestProvidersListSDK(t *testing.T) {
	ctx := context.Background()
	client := newClient(t)

	pager := client.NewListPager(nil)

	var got []string

	for pager.More() {
		page, err := pager.NextPage(ctx)
		require.NoError(t, err)

		for _, p := range page.Value {
			require.NotNil(t, p.Namespace)
			require.NotNil(t, p.RegistrationState)
			got = append(got, *p.Namespace)
		}
	}

	assert.Contains(t, got, "Microsoft.Compute")
	assert.Contains(t, got, "Microsoft.KeyVault")
}

func TestProviderGetSDK(t *testing.T) {
	ctx := context.Background()
	client := newClient(t)

	resp, err := client.Get(ctx, "Microsoft.Storage", nil)
	require.NoError(t, err)

	require.NotNil(t, resp.Namespace)
	assert.Equal(t, "Microsoft.Storage", *resp.Namespace)
	assert.True(t, slices.ContainsFunc(resp.ResourceTypes, func(rt *armresources.ProviderResourceType) bool {
		return *rt.ResourceType == "storageAccounts" && *rt.APIVersions[0] > "2025-01-01"
	}))
	require.NotNil(t, resp.RegistrationState)
	assert.Equal(t, "Registered", *resp.RegistrationState)
}

// TestEventHubProviderSDK: a namespace every client may ask for is listed with
// the versions of its nested types; "az resource show" reads them.
func TestEventHubProviderSDK(t *testing.T) {
	resp, err := newClient(t).Get(context.Background(), "Microsoft.EventHub", nil)
	require.NoError(t, err)

	versions := map[string]int{}
	for _, rt := range resp.ResourceTypes {
		versions[*rt.ResourceType] = len(rt.APIVersions)
	}

	for _, typ := range []string{"namespaces", "namespaces/eventhubs", "namespaces/eventhubs/consumergroups"} {
		assert.Greater(t, versions[typ], 1, typ)
	}
}

func TestProviderGetIsCaseInsensitive(t *testing.T) {
	ctx := context.Background()
	client := newClient(t)

	resp, err := client.Get(ctx, "microsoft.keyvault", nil)
	require.NoError(t, err)

	require.NotNil(t, resp.Namespace)
	assert.Equal(t, "Microsoft.KeyVault", *resp.Namespace)
}

func TestProviderRegisterUnregisterSDK(t *testing.T) {
	ctx := context.Background()
	client := newClient(t)

	// Seeded NotRegistered.
	got, err := client.Get(ctx, "Microsoft.KeyVault", nil)
	require.NoError(t, err)
	require.NotNil(t, got.RegistrationState)
	assert.Equal(t, "NotRegistered", *got.RegistrationState)

	reg, err := client.Register(ctx, "Microsoft.KeyVault", nil)
	require.NoError(t, err)
	require.NotNil(t, reg.RegistrationState)
	assert.Equal(t, "Registered", *reg.RegistrationState)

	// Persisted across a fresh Get on the same server.
	after, err := client.Get(ctx, "Microsoft.KeyVault", nil)
	require.NoError(t, err)
	assert.Equal(t, "Registered", *after.RegistrationState)

	unreg, err := client.Unregister(ctx, "Microsoft.KeyVault", nil)
	require.NoError(t, err)
	require.NotNil(t, unreg.RegistrationState)
	assert.Equal(t, "Unregistered", *unreg.RegistrationState)
}

func TestProviderGetUnknownNamespace(t *testing.T) {
	ctx := context.Background()
	client := newClient(t)

	_, err := client.Get(ctx, "Microsoft.DoesNotExist", nil)
	require.Error(t, err)
}
