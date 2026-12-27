package providers_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

func fullServer(t *testing.T) (*httptest.Server, *arm.ClientOptions) {
	t.Helper()

	ts := httptest.NewTLSServer(azureserver.New(azureserver.DriversFrom(cloudemu.NewAzure(config.WithAzureSubscriptions(subID)))))
	t.Cleanup(ts.Close)

	return ts, &arm.ClientOptions{ClientOptions: azcore.ClientOptions{
		Cloud: cloud.Configuration{Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
			cloud.ResourceManager: {Endpoint: ts.URL, Audience: "https://management.azure.com"},
		}},
		Transport: ts.Client(),
		Retry:     policy.RetryOptions{MaxRetries: -1},
	}}
}

func putVNet(t *testing.T, ts *httptest.Server, name string) (int, string) {
	t.Helper()

	url := ts.URL + "/subscriptions/" + subID + "/resourceGroups/rg1/providers/Microsoft.Network/virtualNetworks/" + name +
		"?api-version=2023-09-01"

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPut, url,
		strings.NewReader(`{"location":"eastus","properties":{"addressSpace":{"addressPrefixes":["10.0.0.0/16"]}}}`))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")

	resp, err := ts.Client().Do(req)
	require.NoError(t, err)

	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)

	return resp.StatusCode, string(body)
}

// TestUnregisteredNamespaceRefusesWrites checks MissingSubscriptionRegistration
// after an unregister, and that register lifts it.
func TestUnregisteredNamespaceRefusesWrites(t *testing.T) {
	ctx := context.Background()
	ts, opts := fullServer(t)

	groups, err := armresources.NewResourceGroupsClient(subID, sdkconfig.AzureCredential(), opts)
	require.NoError(t, err)
	_, err = groups.CreateOrUpdate(ctx, "rg1", armresources.ResourceGroup{Location: to.Ptr("eastus")}, nil)
	require.NoError(t, err)

	client, err := armresources.NewProvidersClient(subID, sdkconfig.AzureCredential(), opts)
	require.NoError(t, err)

	_, err = client.Unregister(ctx, "Microsoft.Network", nil)
	require.NoError(t, err)

	code, body := putVNet(t, ts, "vn1")
	assert.Equal(t, http.StatusConflict, code)
	assert.Contains(t, body, "MissingSubscriptionRegistration")
	assert.Contains(t, body, "The subscription is not registered to use namespace 'Microsoft.Network'.")

	_, err = client.Register(ctx, "Microsoft.Network", nil)
	require.NoError(t, err)

	code, body = putVNet(t, ts, "vn1")
	assert.Less(t, code, http.StatusMultipleChoices, body)
}

// TestFirstUseRegistersNamespace checks that creating into a namespace that
// starts NotRegistered registers it, as the clients that create resources do.
func TestFirstUseRegistersNamespace(t *testing.T) {
	ctx := context.Background()
	ts, opts := fullServer(t)

	client, err := armresources.NewProvidersClient(subID, sdkconfig.AzureCredential(), opts)
	require.NoError(t, err)

	before, err := client.Get(ctx, "Microsoft.ManagedIdentity", nil)
	require.NoError(t, err)
	require.Equal(t, "NotRegistered", *before.RegistrationState)

	groups, err := armresources.NewResourceGroupsClient(subID, sdkconfig.AzureCredential(), opts)
	require.NoError(t, err)
	_, err = groups.CreateOrUpdate(ctx, "rg1", armresources.ResourceGroup{Location: to.Ptr("eastus")}, nil)
	require.NoError(t, err)

	url := ts.URL + "/subscriptions/" + subID +
		"/resourceGroups/rg1/providers/Microsoft.ManagedIdentity/userAssignedIdentities/id1?api-version=2023-01-31"
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, url, strings.NewReader(`{"location":"eastus"}`))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")

	resp, err := ts.Client().Do(req)
	require.NoError(t, err)
	resp.Body.Close()
	require.Less(t, resp.StatusCode, http.StatusMultipleChoices)

	after, err := client.Get(ctx, "Microsoft.ManagedIdentity", nil)
	require.NoError(t, err)
	assert.Equal(t, "Registered", *after.RegistrationState)
}

func TestProviderResourceTypesAndTenantScope(t *testing.T) {
	ctx := context.Background()
	_, opts := fullServer(t)

	types, err := armresources.NewProviderResourceTypesClient(subID, sdkconfig.AzureCredential(), opts)
	require.NoError(t, err)

	list, err := types.List(ctx, "Microsoft.Storage", nil)
	require.NoError(t, err)
	assert.True(t, slices.ContainsFunc(list.Value, func(rt *armresources.ProviderResourceType) bool {
		return *rt.ResourceType == "storageAccounts"
	}))

	_, err = types.List(ctx, "Microsoft.Nope", nil)

	var re *azcore.ResponseError
	require.True(t, errors.As(err, &re))
	assert.Equal(t, "InvalidResourceNamespace", re.ErrorCode)

	client, err := armresources.NewProvidersClient(subID, sdkconfig.AzureCredential(), opts)
	require.NoError(t, err)

	tenant, err := client.GetAtTenantScope(ctx, "Microsoft.Storage", nil)
	require.NoError(t, err)
	assert.Equal(t, "/providers/Microsoft.Storage", *tenant.ID)
	assert.Nil(t, tenant.RegistrationState, "a tenant-scope provider has no registration state")

	pager := client.NewListAtTenantScopePager(nil)
	page, err := pager.NextPage(ctx)
	require.NoError(t, err)
	assert.NotEmpty(t, page.Value)
}

// TestFeaturesListingIsEmpty covers the Microsoft.Features listing Terraform
// reads before it registers a provider: cloudemu models no preview features.
func TestFeaturesListingIsEmpty(t *testing.T) {
	ts, _ := fullServer(t)

	for _, path := range []string{
		"/subscriptions/" + subID + "/providers/Microsoft.Features/features?api-version=2021-07-01",
		"/subscriptions/" + subID + "/providers/Microsoft.Features/providers/Microsoft.Sql/features?api-version=2021-07-01",
	} {
		resp, err := ts.Client().Get(ts.URL + path)
		require.NoError(t, err)

		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()

		assert.Equal(t, http.StatusOK, resp.StatusCode, path)
		assert.JSONEq(t, `{"value":[]}`, string(body), path)
	}
}

// TestDeploymentRegistersTemplateProviders checks that a template deployment
// registers the namespaces its resources use, while a direct write into the
// same unregistered namespace is still refused.
func TestDeploymentRegistersTemplateProviders(t *testing.T) {
	ctx := context.Background()
	ts, opts := fullServer(t)

	groups, err := armresources.NewResourceGroupsClient(subID, sdkconfig.AzureCredential(), opts)
	require.NoError(t, err)
	_, err = groups.CreateOrUpdate(ctx, "rg1", armresources.ResourceGroup{Location: to.Ptr("eastus")}, nil)
	require.NoError(t, err)

	client, err := armresources.NewProvidersClient(subID, sdkconfig.AzureCredential(), opts)
	require.NoError(t, err)

	_, err = client.Unregister(ctx, "Microsoft.Network", nil)
	require.NoError(t, err)

	code, _ := putVNet(t, ts, "direct")
	require.Equal(t, http.StatusConflict, code)

	deps, err := armresources.NewDeploymentsClient(subID, sdkconfig.AzureCredential(), opts)
	require.NoError(t, err)

	template := map[string]any{
		"$schema":        "https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#",
		"contentVersion": "1.0.0.0",
		"resources": []any{map[string]any{
			"type": "Microsoft.Network/virtualNetworks", "apiVersion": "2023-04-01", "name": "viatemplate", "location": "eastus",
			"properties": map[string]any{"addressSpace": map[string]any{"addressPrefixes": []any{"10.9.0.0/16"}}},
		}},
	}

	poller, err := deps.BeginCreateOrUpdate(ctx, "rg1", "reg", armresources.Deployment{Properties: &armresources.DeploymentProperties{
		Mode: to.Ptr(armresources.DeploymentModeIncremental), Template: template,
	}}, nil)
	require.NoError(t, err)

	res, err := poller.PollUntilDone(ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, armresources.ProvisioningStateSucceeded, *res.Properties.ProvisioningState)

	got, err := client.Get(ctx, "Microsoft.Network", nil)
	require.NoError(t, err)
	assert.Equal(t, "Registered", *got.RegistrationState)
}

// TestUnregisterRefusedWhileResourcesExist checks that a namespace the
// subscription still has resources of cannot be unregistered.
func TestUnregisterRefusedWhileResourcesExist(t *testing.T) {
	ctx := context.Background()
	ts, opts := fullServer(t)

	groups, err := armresources.NewResourceGroupsClient(subID, sdkconfig.AzureCredential(), opts)
	require.NoError(t, err)
	_, err = groups.CreateOrUpdate(ctx, "rg1", armresources.ResourceGroup{Location: to.Ptr("eastus")}, nil)
	require.NoError(t, err)

	code, body := putVNet(t, ts, "inuse")
	require.Less(t, code, http.StatusMultipleChoices, body)

	client, err := armresources.NewProvidersClient(subID, sdkconfig.AzureCredential(), opts)
	require.NoError(t, err)

	_, err = client.Unregister(ctx, "Microsoft.Network", nil)

	var re *azcore.ResponseError
	require.True(t, errors.As(err, &re), "err = %v", err)
	assert.Equal(t, http.StatusConflict, re.StatusCode)

	got, err := client.Get(ctx, "Microsoft.Network", nil)
	require.NoError(t, err)
	assert.Equal(t, "Registered", *got.RegistrationState)
}

// TestResourcesProviderListsDeployments checks that Microsoft.Resources lists
// the deployments type: azurerm looks up its api-version before it deletes the
// nested deployments a template deployment created.
func TestResourcesProviderListsDeployments(t *testing.T) {
	_, opts := fullServer(t)

	client, err := armresources.NewProvidersClient(subID, sdkconfig.AzureCredential(), opts)
	require.NoError(t, err)

	p, err := client.Get(context.Background(), "Microsoft.Resources", nil)
	require.NoError(t, err)

	var names []string
	for _, rt := range p.ResourceTypes {
		names = append(names, *rt.ResourceType)
	}

	assert.Contains(t, names, "deployments")
}

// The Azure CLI reads the locations of these types before it creates one.
func TestContainerAppsTypesAreListed(t *testing.T) {
	_, opts := fullServer(t)

	client, err := armresources.NewProvidersClient(subID, sdkconfig.AzureCredential(), opts)
	require.NoError(t, err)

	app, err := client.Get(context.Background(), "Microsoft.App", nil)
	require.NoError(t, err)

	locations := map[string]int{}
	for _, rt := range app.ResourceTypes {
		locations[*rt.ResourceType] = len(rt.Locations)
	}

	for _, typ := range []string{"managedEnvironments", "containerApps", "jobs"} {
		assert.Positive(t, locations[typ], typ)
	}
}
