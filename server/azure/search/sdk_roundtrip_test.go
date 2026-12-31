package search_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/search/armsearch"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

func armClientOptions(ts *httptest.Server) *arm.ClientOptions {
	return &arm.ClientOptions{
		ClientOptions: azcore.ClientOptions{
			Cloud: cloud.Configuration{
				ActiveDirectoryAuthorityHost: "https://login.microsoftonline.com/",
				Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
					cloud.ResourceManager: {Endpoint: ts.URL, Audience: "https://management.azure.com"},
				},
			},
			Transport: ts.Client(),
			Retry:     policy.RetryOptions{MaxRetries: -1},
		},
	}
}

const (
	sub  = "sub-1"
	rg   = "rg-1"
	svcN = "mysearch"
)

func armBase() string {
	return "/subscriptions/" + sub + "/resourceGroups/" + rg + "/providers/Microsoft.Search/searchServices"
}

func newServer(t *testing.T) string {
	t.Helper()

	cloud := cloudemu.NewAzure()
	srv := azureserver.New(azureserver.Drivers{
		SearchControl:   cloud.Search,
		SearchDataPlane: cloud.Search,
	})
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	ensureRG(t, ts.Client(), ts.URL, sub, rg)

	return ts.URL
}

// ensureRG creates a resource group so tests can PUT resources into it. Real
// Azure requires the group to exist first (the emulator enforces this via a
// pre-dispatch gate), so tests must provision it before their resource ops.
func ensureRG(t *testing.T, client *http.Client, baseURL, sub, rg string) {
	t.Helper()

	url := baseURL + "/subscriptions/" + sub + "/resourcegroups/" + rg + "?api-version=2021-04-01"

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPut, url,
		bytes.NewReader([]byte(`{"location":"eastus"}`)))
	require.NoError(t, err)

	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	require.Truef(t, resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated,
		"ensureRG %s: unexpected status %d", url, resp.StatusCode)
}

func do(t *testing.T, method, url string, body any) map[string]any {
	t.Helper()

	var rdr io.Reader

	if body != nil {
		b, err := json.Marshal(body)
		require.NoError(t, err)
		rdr = bytes.NewReader(b)
	}

	req, err := http.NewRequest(method, sdkconfig.WithAPIVersion(url, "2025-05-01"), rdr)
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)
	require.Equalf(t, http.StatusOK, resp.StatusCode, "method=%s url=%s body=%s", method, url, raw)

	out := map[string]any{}
	if len(bytes.TrimSpace(raw)) > 0 && bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
		require.NoError(t, json.Unmarshal(raw, &out), "body=%s", raw)
	}

	return out
}

func props(m map[string]any) map[string]any {
	p, _ := m["properties"].(map[string]any)

	return p
}

func TestServiceLifecycleAndKeys(t *testing.T) {
	url := newServer(t)

	svc := do(t, http.MethodPut, url+armBase()+"/"+svcN, map[string]any{
		"location": "eastus", "sku": map[string]any{"name": "standard"},
		"properties": map[string]any{"replicaCount": 2, "partitionCount": 1},
	})
	assert.Equal(t, svcN, svc["name"])
	assert.NotEmpty(t, props(svc)["endpoint"])

	got := do(t, http.MethodGet, url+armBase()+"/"+svcN, nil)
	assert.EqualValues(t, 2, props(got)["replicaCount"])

	list := do(t, http.MethodGet, url+armBase(), nil)
	assert.Len(t, list["value"], 1)

	keys := do(t, http.MethodPost, url+armBase()+"/"+svcN+"/listAdminKeys", map[string]any{})
	require.NotEmpty(t, keys["primaryKey"])

	regen := do(t, http.MethodPost, url+armBase()+"/"+svcN+"/regenerateAdminKey/primary", map[string]any{})
	assert.NotEqual(t, keys["primaryKey"], regen["primaryKey"])

	qk := do(t, http.MethodPost, url+armBase()+"/"+svcN+"/createQueryKey/reader", map[string]any{})
	require.NotEmpty(t, qk["key"])

	qkeys := do(t, http.MethodPost, url+armBase()+"/"+svcN+"/listQueryKeys", map[string]any{})
	assert.GreaterOrEqual(t, len(qkeys["value"].([]any)), 2)
}

func TestSharedPrivateLinkAndPEC(t *testing.T) {
	url := newServer(t)
	do(t, http.MethodPut, url+armBase()+"/"+svcN, map[string]any{"location": "eastus"})

	spl := do(t, http.MethodPut, url+armBase()+"/"+svcN+"/sharedPrivateLinkResources/blob", map[string]any{
		"properties": map[string]any{"groupId": "blob", "privateLinkResourceId": "/sub/x"},
	})
	assert.Equal(t, "blob", spl["name"])

	pec := do(t, http.MethodPut, url+armBase()+"/"+svcN+"/privateEndpointConnections/pec1", map[string]any{
		"properties": map[string]any{"privateLinkServiceConnectionState": map[string]any{"status": "Approved"}},
	})
	assert.Equal(t, "pec1", pec["name"])

	assert.Len(t, do(t, http.MethodGet, url+armBase()+"/"+svcN+"/sharedPrivateLinkResources", nil)["value"], 1)
	assert.Len(t, do(t, http.MethodGet, url+armBase()+"/"+svcN+"/privateEndpointConnections", nil)["value"], 1)
}

func TestAdminKeyRegenerationPersists(t *testing.T) {
	url := newServer(t)
	do(t, http.MethodPut, url+armBase()+"/"+svcN, map[string]any{"location": "eastus"})

	orig := do(t, http.MethodPost, url+armBase()+"/"+svcN+"/listAdminKeys", map[string]any{})
	regen := do(t, http.MethodPost, url+armBase()+"/"+svcN+"/regenerateAdminKey/primary", map[string]any{})
	require.NotEqual(t, orig["primaryKey"], regen["primaryKey"])

	// A subsequent list must return the rotated key, not the original.
	after := do(t, http.MethodPost, url+armBase()+"/"+svcN+"/listAdminKeys", map[string]any{})
	assert.Equal(t, regen["primaryKey"], after["primaryKey"])
	assert.Equal(t, orig["secondaryKey"], after["secondaryKey"], "untouched key stays stable")
}

func TestAdminKeyRegenerationRejectsUnknownKind(t *testing.T) {
	url := newServer(t)
	do(t, http.MethodPut, url+armBase()+"/"+svcN, map[string]any{"location": "eastus"})

	orig := do(t, http.MethodPost, url+armBase()+"/"+svcN+"/listAdminKeys", map[string]any{})

	req, err := http.NewRequestWithContext(
		context.Background(),
		http.MethodPost,
		sdkconfig.WithAPIVersion(url+armBase()+"/"+svcN+"/regenerateAdminKey/bogus", "2025-05-01"),
		bytes.NewReader([]byte(`{}`)),
	)
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)

	after := do(t, http.MethodPost, url+armBase()+"/"+svcN+"/listAdminKeys", map[string]any{})
	assert.Equal(t, orig["primaryKey"], after["primaryKey"], "primary key must remain unchanged")
	assert.Equal(t, orig["secondaryKey"], after["secondaryKey"], "secondary key must remain unchanged")

	// Valid key kinds are accepted regardless of letter case.
	regenPrimary := do(t, http.MethodPost, url+armBase()+"/"+svcN+"/regenerateAdminKey/PRIMARY", map[string]any{})
	assert.NotEqual(t, orig["primaryKey"], regenPrimary["primaryKey"])
	assert.Equal(t, orig["secondaryKey"], regenPrimary["secondaryKey"])

	regenSecondary := do(t, http.MethodPost, url+armBase()+"/"+svcN+"/regenerateAdminKey/Secondary", map[string]any{})
	assert.Equal(t, regenPrimary["primaryKey"], regenSecondary["primaryKey"])
	assert.NotEqual(t, orig["secondaryKey"], regenSecondary["secondaryKey"])
}

func TestKeyActionMethodEnforced(t *testing.T) {
	url := newServer(t)
	do(t, http.MethodPut, url+armBase()+"/"+svcN, map[string]any{"location": "eastus"})

	// listAdminKeys requires POST; a GET must not leak keys.
	req, _ := http.NewRequest(http.MethodGet, sdkconfig.WithAPIVersion(url+armBase()+"/"+svcN+"/listAdminKeys", "2025-05-01"), nil)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, http.StatusMethodNotAllowed, resp.StatusCode)

	// deleteQueryKey requires DELETE; a stray GET must not delete.
	req2, _ := http.NewRequest(http.MethodGet, sdkconfig.WithAPIVersion(url+armBase()+"/"+svcN+"/deleteQueryKey/somekey", "2025-05-01"), nil)
	resp2, err := http.DefaultClient.Do(req2)
	require.NoError(t, err)
	resp2.Body.Close()
	assert.Equal(t, http.StatusMethodNotAllowed, resp2.StatusCode)
}

func TestServiceNotFound(t *testing.T) {
	url := newServer(t)

	req, _ := http.NewRequest(http.MethodGet, sdkconfig.WithAPIVersion(url+armBase()+"/ghost", "2025-05-01"), nil)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
}

func TestServiceParityIdentityUniquenessValidationAndDelete(t *testing.T) {
	cloudP := cloudemu.NewAzure()
	srv := azureserver.New(azureserver.Drivers{
		SearchControl:   cloudP.Search,
		SearchDataPlane: cloudP.Search,
	})
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	ensureRG(t, ts.Client(), ts.URL, sub, rg)
	ensureRG(t, ts.Client(), ts.URL, sub, "rg-2")

	// Identity + disableLocalAuth always present on GET (fixes Terraform drift).
	created := do(t, http.MethodPut, ts.URL+armBase()+"/"+svcN, map[string]any{
		"location": "East US",
		"sku":      map[string]any{"name": "standard"},
		"identity": map[string]any{"type": "SystemAssigned"},
	})
	idObj, ok := created["identity"].(map[string]any)
	require.True(t, ok, "identity must be returned")
	assert.NotEmpty(t, idObj["principalId"])
	assert.NotEmpty(t, idObj["tenantId"])

	got := do(t, http.MethodGet, ts.URL+armBase()+"/"+svcN, nil)
	disableVal, hasDisable := props(got)["disableLocalAuth"]
	require.True(t, hasDisable, "disableLocalAuth must always be present on GET")
	assert.Equal(t, false, disableVal)

	// Normalized equivalent location PUT must succeed.
	do(t, http.MethodPut, ts.URL+armBase()+"/"+svcN, map[string]any{"location": "eastus"})

	// PATCH disableLocalAuth and identity must persist.
	patchedAuth := do(t, http.MethodPatch, ts.URL+armBase()+"/"+svcN, map[string]any{
		"properties": map[string]any{"disableLocalAuth": true},
	})
	assert.Equal(t, true, props(patchedAuth)["disableLocalAuth"])

	afterAuth := do(t, http.MethodGet, ts.URL+armBase()+"/"+svcN, nil)
	assert.Equal(t, true, props(afterAuth)["disableLocalAuth"])

	patchedID := do(t, http.MethodPatch, ts.URL+armBase()+"/"+svcN, map[string]any{
		"identity": map[string]any{"type": "None"},
	})
	assert.Nil(t, patchedID["identity"])

	patchedID2 := do(t, http.MethodPatch, ts.URL+armBase()+"/"+svcN, map[string]any{
		"identity": map[string]any{"type": "SystemAssigned"},
	})
	idObj2, ok := patchedID2["identity"].(map[string]any)
	require.True(t, ok)
	assert.NotEmpty(t, idObj2["principalId"])
	assert.NotEmpty(t, idObj2["tenantId"])

	// Digit-leading name with serverless SKU succeeds; hyphen as second char fails.
	do(t, http.MethodPut, ts.URL+armBase()+"/1abc", map[string]any{
		"location": "eastus",
		"sku":      map[string]any{"name": "serverless"},
	})

	reqBadName, err := http.NewRequestWithContext(context.Background(), http.MethodPut,
		sdkconfig.WithAPIVersion(ts.URL+armBase()+"/a-b", "2025-05-01"),
		bytes.NewReader([]byte(`{"location":"eastus"}`)))
	require.NoError(t, err)
	respBadName, err := ts.Client().Do(reqBadName)
	require.NoError(t, err)
	respBadName.Body.Close()
	assert.Equal(t, http.StatusBadRequest, respBadName.StatusCode)

	// Same name in another resource group must be rejected with 409 Conflict.
	rg2URL := ts.URL + "/subscriptions/" + sub + "/resourceGroups/rg-2/providers/Microsoft.Search/searchServices/" + svcN
	reqDup, err := http.NewRequestWithContext(context.Background(), http.MethodPut,
		sdkconfig.WithAPIVersion(rg2URL, "2025-05-01"), bytes.NewReader([]byte(`{"location":"eastus"}`)))
	require.NoError(t, err)
	respDup, err := ts.Client().Do(reqDup)
	require.NoError(t, err)
	respDup.Body.Close()
	assert.Equal(t, http.StatusConflict, respDup.StatusCode)

	// Location change must return 409 Conflict with InvalidResourceLocation.
	reqLoc, err := http.NewRequestWithContext(context.Background(), http.MethodPut,
		sdkconfig.WithAPIVersion(ts.URL+armBase()+"/"+svcN, "2025-05-01"), bytes.NewReader([]byte(`{"location":"westus"}`)))
	require.NoError(t, err)
	respLoc, err := ts.Client().Do(reqLoc)
	require.NoError(t, err)
	locRaw, _ := io.ReadAll(respLoc.Body)
	respLoc.Body.Close()
	assert.Equal(t, http.StatusConflict, respLoc.StatusCode)
	var locErr map[string]any
	require.NoError(t, json.Unmarshal(locRaw, &locErr))
	assert.Equal(t, "InvalidResourceLocation", locErr["error"].(map[string]any)["code"])

	reqBadSKU, err := http.NewRequestWithContext(context.Background(), http.MethodPut,
		sdkconfig.WithAPIVersion(ts.URL+armBase()+"/badsku", "2025-05-01"),
		bytes.NewReader([]byte(`{"location":"eastus","sku":{"name":"invalid"}}`)))
	require.NoError(t, err)
	respBadSKU, err := ts.Client().Do(reqBadSKU)
	require.NoError(t, err)
	respBadSKU.Body.Close()
	assert.Equal(t, http.StatusBadRequest, respBadSKU.StatusCode)

	// DELETE of a missing service must return 204 No Content.
	reqDel, err := http.NewRequestWithContext(context.Background(), http.MethodDelete,
		sdkconfig.WithAPIVersion(ts.URL+armBase()+"/does-not-exist", "2025-05-01"), nil)
	require.NoError(t, err)
	respDel, err := ts.Client().Do(reqDel)
	require.NoError(t, err)
	respDel.Body.Close()
	assert.Equal(t, http.StatusNoContent, respDel.StatusCode)
}

// --- real armsearch (Microsoft.Search control-plane) SDK roundtrip ---
//
// Azure ships no Go data-plane search SDK (no azsearch/azsearchindex module),
// so wire compatibility for the {service}.search.windows.net data plane is
// covered by the explicit paren-form tests in dataplane_roundtrip_test.go.

func newSearchClientFactory(t *testing.T) *armsearch.ClientFactory {
	t.Helper()

	cloudP := cloudemu.NewAzure()
	srv := azureserver.New(azureserver.Drivers{SearchControl: cloudP.Search})
	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)

	ensureRG(t, ts.Client(), ts.URL, sub, rg)

	cf, err := armsearch.NewClientFactory(sub, sdkconfig.AzureCredential(), armClientOptions(ts))
	require.NoError(t, err)

	return cf
}

func TestSDKSearchServiceAndKeys(t *testing.T) {
	cf := newSearchClientFactory(t)
	ctx := context.Background()
	services := cf.NewServicesClient()

	poller, err := services.BeginCreateOrUpdate(ctx, rg, svcN, armsearch.Service{
		Location: to.Ptr("eastus"),
		SKU:      &armsearch.SKU{Name: to.Ptr(armsearch.SKUNameStandard)},
	}, nil, nil)
	require.NoError(t, err)

	created, err := poller.PollUntilDone(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, created.Name)
	assert.Equal(t, svcN, *created.Name)

	got, err := services.Get(ctx, rg, svcN, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, "eastus", *got.Location)

	// Admin-key rotation must be observable via the real client.
	admin := cf.NewAdminKeysClient()

	orig, err := admin.Get(ctx, rg, svcN, nil, nil)
	require.NoError(t, err)
	require.NotNil(t, orig.PrimaryKey)

	regen, err := admin.Regenerate(ctx, rg, svcN, armsearch.AdminKeyKindPrimary, nil, nil)
	require.NoError(t, err)
	assert.NotEqual(t, *orig.PrimaryKey, *regen.PrimaryKey)

	after, err := admin.Get(ctx, rg, svcN, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, *regen.PrimaryKey, *after.PrimaryKey, "rotation must persist")

	// Query keys create + list.
	query := cf.NewQueryKeysClient()

	qk, err := query.Create(ctx, rg, svcN, "reader", nil, nil)
	require.NoError(t, err)
	require.NotNil(t, qk.Key)

	qpage, err := query.NewListBySearchServicePager(rg, svcN, nil, nil).NextPage(ctx)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, len(qpage.Value), 2)

	page, err := services.NewListByResourceGroupPager(rg, nil, nil).NextPage(ctx)
	require.NoError(t, err)
	assert.Len(t, page.Value, 1)

	_, err = services.Delete(ctx, rg, svcN, nil, nil)
	require.NoError(t, err)
}

func TestSDKSharedPrivateLinkDeleteAndPECDescription(t *testing.T) {
	cf := newSearchClientFactory(t)
	ctx := context.Background()

	poller, err := cf.NewServicesClient().BeginCreateOrUpdate(ctx, rg, svcN, armsearch.Service{
		Location: to.Ptr("eastus"),
		SKU:      &armsearch.SKU{Name: to.Ptr(armsearch.SKUNameStandard)},
	}, nil, nil)
	require.NoError(t, err)
	_, err = poller.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	// Shared private link DELETE returns 204 (both existing and missing).
	splClient := cf.NewSharedPrivateLinkResourcesClient()
	splPoller, err := splClient.BeginCreateOrUpdate(ctx, rg, svcN, "blob-link", armsearch.SharedPrivateLinkResource{
		Properties: &armsearch.SharedPrivateLinkResourceProperties{
			GroupID:               to.Ptr("blob"),
			PrivateLinkResourceID: to.Ptr("/subscriptions/" + sub + "/resourceGroups/" + rg + "/providers/Microsoft.Storage/storageAccounts/st1"),
		},
	}, nil, nil)
	require.NoError(t, err)
	_, err = splPoller.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	delPoller, err := splClient.BeginDelete(ctx, rg, svcN, "blob-link", nil, nil)
	require.NoError(t, err)
	_, err = delPoller.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	missingPoller, err := splClient.BeginDelete(ctx, rg, svcN, "blob-link", nil, nil)
	require.NoError(t, err)
	_, err = missingPoller.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	_, err = splClient.Get(ctx, rg, svcN, "blob-link", nil, nil)
	var respErr *azcore.ResponseError
	require.ErrorAs(t, err, &respErr)
	assert.Equal(t, http.StatusNotFound, respErr.StatusCode)

	// Deleting a shared private link on a missing service must return 404.
	_, err = splClient.BeginDelete(ctx, rg, "missing-search-svc", "blob", nil, nil)
	var missingSvcErr *azcore.ResponseError
	require.ErrorAs(t, err, &missingSvcErr)
	assert.Equal(t, http.StatusNotFound, missingSvcErr.StatusCode)

	// Private endpoint connection preserves description across update, get, and list.
	pecClient := cf.NewPrivateEndpointConnectionsClient()
	const desc = "approved for search app"

	updated, err := pecClient.Update(ctx, rg, svcN, "pec-1", armsearch.PrivateEndpointConnection{
		Properties: &armsearch.PrivateEndpointConnectionProperties{
			PrivateLinkServiceConnectionState: &armsearch.PrivateEndpointConnectionPropertiesPrivateLinkServiceConnectionState{
				Status:      to.Ptr(armsearch.PrivateLinkServiceConnectionStatusApproved),
				Description: to.Ptr(desc),
			},
		},
	}, nil, nil)
	require.NoError(t, err)
	require.NotNil(t, updated.Properties)
	require.NotNil(t, updated.Properties.PrivateLinkServiceConnectionState)
	require.NotNil(t, updated.Properties.PrivateLinkServiceConnectionState.Description)
	assert.Equal(t, desc, *updated.Properties.PrivateLinkServiceConnectionState.Description)

	got, err := pecClient.Get(ctx, rg, svcN, "pec-1", nil, nil)
	require.NoError(t, err)
	require.NotNil(t, got.Properties.PrivateLinkServiceConnectionState.Description)
	assert.Equal(t, desc, *got.Properties.PrivateLinkServiceConnectionState.Description)

	page, err := pecClient.NewListByServicePager(rg, svcN, nil, nil).NextPage(ctx)
	require.NoError(t, err)
	require.Len(t, page.Value, 1)
	require.NotNil(t, page.Value[0].Properties.PrivateLinkServiceConnectionState.Description)
	assert.Equal(t, desc, *page.Value[0].Properties.PrivateLinkServiceConnectionState.Description)
}
