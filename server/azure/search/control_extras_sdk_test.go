package search_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/search/armsearch"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureprovider "github.com/stackshy/cloudemu/v2/providers/azure"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
	srchdriver "github.com/stackshy/cloudemu/v2/services/azuresearch/driver"
)

func newSearchExtrasFixture(t *testing.T) (*armsearch.ClientFactory, *azureprovider.Provider, *httptest.Server) {
	t.Helper()

	cloudP := cloudemu.NewAzure()
	srv := azureserver.New(azureserver.Drivers{
		SearchControl: cloudP.Search,
		Operations:    cloudP.Operations,
	})
	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)

	ensureRG(t, ts.Client(), ts.URL, sub, rg)

	cf, err := armsearch.NewClientFactory(sub, sdkconfig.AzureCredential(), armClientOptions(ts))
	require.NoError(t, err)

	return cf, cloudP, ts
}

func assertSearchHTTPStatus(t *testing.T, err error, wantStatus int, wantCode string) {
	t.Helper()

	var respErr *azcore.ResponseError
	require.ErrorAs(t, err, &respErr)
	assert.Equal(t, wantStatus, respErr.StatusCode)
	assert.Equal(t, wantCode, respErr.ErrorCode)
}

func assertRawARMError(t *testing.T, resp *http.Response, wantStatus int, wantCode string) {
	t.Helper()
	defer resp.Body.Close()

	assert.Equal(t, wantStatus, resp.StatusCode)

	var env struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}

	require.NoError(t, json.NewDecoder(resp.Body).Decode(&env))
	assert.Equal(t, wantCode, env.Error.Code)
}

func TestSDKCheckNameAvailabilityAndUsages(t *testing.T) {
	cf, _, ts := newSearchExtrasFixture(t)
	ctx := context.Background()
	services := cf.NewServicesClient()
	usages := cf.NewUsagesClient()
	mgmt := cf.NewManagementClient()

	avail, err := services.CheckNameAvailability(ctx, armsearch.CheckNameAvailabilityInput{Name: to.Ptr(svcN)}, nil, nil)
	require.NoError(t, err)
	require.NotNil(t, avail.IsNameAvailable)
	assert.True(t, *avail.IsNameAvailable)

	invalid, err := services.CheckNameAvailability(ctx, armsearch.CheckNameAvailabilityInput{Name: to.Ptr("a-b")}, nil, nil)
	require.NoError(t, err)
	require.NotNil(t, invalid.IsNameAvailable)
	assert.False(t, *invalid.IsNameAvailable)
	require.NotNil(t, invalid.Reason)
	assert.Equal(t, armsearch.UnavailableNameReasonInvalid, *invalid.Reason)

	before, err := mgmt.UsageBySubscriptionSKU(ctx, "eastus", "standard", nil, nil)
	require.NoError(t, err)
	require.NotNil(t, before.CurrentValue)
	assert.EqualValues(t, 0, *before.CurrentValue)

	poller, err := services.BeginCreateOrUpdate(ctx, rg, svcN, armsearch.Service{
		Location: to.Ptr("East US"),
		SKU:      &armsearch.SKU{Name: to.Ptr(armsearch.SKUNameStandard)},
	}, nil, nil)
	require.NoError(t, err)
	_, err = poller.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	taken, err := services.CheckNameAvailability(ctx, armsearch.CheckNameAvailabilityInput{Name: to.Ptr(svcN)}, nil, nil)
	require.NoError(t, err)
	require.NotNil(t, taken.IsNameAvailable)
	assert.False(t, *taken.IsNameAvailable)
	require.NotNil(t, taken.Reason)
	assert.Equal(t, armsearch.UnavailableNameReasonAlreadyExists, *taken.Reason)

	page, err := usages.NewListBySubscriptionPager("eastus", nil, nil).NextPage(ctx)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, len(page.Value), 8)

	after, err := mgmt.UsageBySubscriptionSKU(ctx, "eastus", "standard", nil, nil)
	require.NoError(t, err)
	assert.EqualValues(t, 1, *after.CurrentValue)

	_, err = mgmt.UsageBySubscriptionSKU(ctx, "eastus", "bogus", nil, nil)
	assertSearchHTTPStatus(t, err, http.StatusNotFound, "ResourceNotFound")

	_, err = services.Delete(ctx, rg, svcN, nil, nil)
	require.NoError(t, err)

	zero, err := mgmt.UsageBySubscriptionSKU(ctx, "eastus", "standard", nil, nil)
	require.NoError(t, err)
	assert.EqualValues(t, 0, *zero.CurrentValue)

	// Resource-group-prefixed checkNameAvailability and locations/usages must not match.
	rgPrefixURL := ts.URL + "/subscriptions/" + sub + "/resourceGroups/" + rg + "/providers/Microsoft.Search"
	for _, tc := range []struct {
		method, path string
	}{
		{http.MethodPost, rgPrefixURL + "/checkNameAvailability?api-version=2025-05-01"},
		{http.MethodGet, rgPrefixURL + "/locations/eastus/usages?api-version=2025-05-01"},
	} {
		req, reqErr := http.NewRequestWithContext(ctx, tc.method, tc.path, bytes.NewReader([]byte(`{"name":"foo","type":"searchServices"}`)))
		require.NoError(t, reqErr)

		resp, doErr := ts.Client().Do(req)
		require.NoError(t, doErr)
		assertRawARMError(t, resp, http.StatusNotImplemented, "NotImplemented")
	}
}

func TestSDKPrivateLinkResourcesNSPAndUpgrade(t *testing.T) {
	cf, cloudP, ts := newSearchExtrasFixture(t)
	ctx := context.Background()
	services := cf.NewServicesClient()

	poller, err := services.BeginCreateOrUpdate(ctx, rg, svcN, armsearch.Service{
		Location: to.Ptr("eastus"),
		SKU:      &armsearch.SKU{Name: to.Ptr(armsearch.SKUNameStandard)},
	}, nil, nil)
	require.NoError(t, err)
	_, err = poller.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	// Private link resources.
	plrClient := cf.NewPrivateLinkResourcesClient()
	plrPage, err := plrClient.NewListSupportedPager(rg, svcN, nil, nil).NextPage(ctx)
	require.NoError(t, err)
	require.Len(t, plrPage.Value, 1)
	assert.Equal(t, "searchService", *plrPage.Value[0].Properties.GroupID)
	assert.Equal(t, "privatelink.search.windows.net", *plrPage.Value[0].Properties.RequiredZoneNames[0])

	_, err = plrClient.NewListSupportedPager(rg, "missing-svc", nil, nil).NextPage(ctx)
	assertSearchHTTPStatus(t, err, http.StatusNotFound, "ResourceNotFound")

	// Named privateLinkResources GET is not part of the Azure API and returns 404.
	plrItemReq, err := http.NewRequestWithContext(ctx, http.MethodGet,
		sdkconfig.WithAPIVersion(ts.URL+armBase()+"/"+svcN+"/privateLinkResources/searchService", "2025-05-01"), nil)
	require.NoError(t, err)

	plrItemResp, err := ts.Client().Do(plrItemReq)
	require.NoError(t, err)
	assertRawARMError(t, plrItemResp, http.StatusNotFound, "InvalidResourceType")

	// NSP configurations: empty list, 404 on missing get/reconcile, then seeded get/list/reconcile.
	nspClient := cf.NewNetworkSecurityPerimeterConfigurationsClient()
	emptyPage, err := nspClient.NewListByServicePager(rg, svcN, nil).NextPage(ctx)
	require.NoError(t, err)
	assert.Empty(t, emptyPage.Value)

	_, err = nspClient.Get(ctx, rg, svcN, "cfg-1", nil)
	assertSearchHTTPStatus(t, err, http.StatusNotFound, "ResourceNotFound")

	_, err = nspClient.BeginReconcile(ctx, rg, svcN, "cfg-1", nil)
	assertSearchHTTPStatus(t, err, http.StatusNotFound, "ResourceNotFound")

	_, err = cloudP.Search.SeedNSPConfiguration(rg, svcN, srchdriver.NSPConfiguration{
		Name:              "cfg-1",
		ProvisioningState: "Updating",
		PerimeterID:       "/subscriptions/" + sub + "/resourceGroups/" + rg + "/providers/Microsoft.Network/networkSecurityPerimeters/p1",
		PerimeterLocation: "eastus",
		PerimeterGUID:     "00000000-0000-0000-0000-000000000001",
		AssociationName:   "assoc-1",
		ProfileName:       "prof-1",
	})
	require.NoError(t, err)

	nspPage, err := nspClient.NewListByServicePager(rg, svcN, nil).NextPage(ctx)
	require.NoError(t, err)
	require.Len(t, nspPage.Value, 1)

	gotNSP, err := nspClient.Get(ctx, rg, svcN, "cfg-1", nil)
	require.NoError(t, err)
	assert.Equal(t, "prof-1", *gotNSP.Properties.Profile.Name)
	assert.Equal(t, "assoc-1", *gotNSP.Properties.ResourceAssociation.Name)

	reconcilePoller, err := nspClient.BeginReconcile(ctx, rg, svcN, "cfg-1", nil)
	require.NoError(t, err)
	_, err = reconcilePoller.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	afterNSP, err := nspClient.Get(ctx, rg, svcN, "cfg-1", nil)
	require.NoError(t, err)
	assert.Equal(t, armsearch.NetworkSecurityPerimeterConfigurationProvisioningStateSucceeded, *afterNSP.Properties.ProvisioningState)

	// Verify raw 202 + Location header on reconcile and fail-closed 404 on unknown action.
	nspBase := ts.URL + armBase() + "/" + svcN + "/networkSecurityPerimeterConfigurations/cfg-1"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		sdkconfig.WithAPIVersion(nspBase+"/reconcile", "2025-05-01"), nil)
	require.NoError(t, err)

	resp, err := ts.Client().Do(req)
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, http.StatusAccepted, resp.StatusCode)
	assert.NotEmpty(t, resp.Header.Get("Location"))

	bogusReq, err := http.NewRequestWithContext(ctx, http.MethodPost,
		sdkconfig.WithAPIVersion(nspBase+"/bogus", "2025-05-01"), nil)
	require.NoError(t, err)

	bogusResp, err := ts.Client().Do(bogusReq)
	require.NoError(t, err)
	assertRawARMError(t, bogusResp, http.StatusNotFound, "InvalidResourceType")

	// Upgrade service (and reject extra path segments).
	upgExtraReq, err := http.NewRequestWithContext(ctx, http.MethodPost,
		sdkconfig.WithAPIVersion(ts.URL+armBase()+"/"+svcN+"/upgrade/extra", "2025-05-01"), nil)
	require.NoError(t, err)

	upgExtraResp, err := ts.Client().Do(upgExtraReq)
	require.NoError(t, err)
	assertRawARMError(t, upgExtraResp, http.StatusNotFound, "InvalidResourceType")

	upgPoller, err := services.BeginUpgrade(ctx, rg, svcN, nil)
	require.NoError(t, err)

	upg, err := upgPoller.PollUntilDone(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, upg.Properties.ServiceUpgradedAt)
	assert.Equal(t, armsearch.UpgradeAvailableNotAvailable, *upg.Properties.UpgradeAvailable)

	gotSvc, err := services.Get(ctx, rg, svcN, nil, nil)
	require.NoError(t, err)
	require.NotNil(t, gotSvc.Properties.ServiceUpgradedAt)

	_, err = services.BeginUpgrade(ctx, rg, "missing-svc", nil)
	assertSearchHTTPStatus(t, err, http.StatusNotFound, "ResourceNotFound")
}
