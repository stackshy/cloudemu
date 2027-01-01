package datafactory_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	azureprovider "github.com/stackshy/cloudemu/v2/providers/azure"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

const (
	subID  = "00000000-0000-0000-0000-000000000000"
	apiVer = "?api-version=2018-06-01"
)

func newServer(t *testing.T) *httptest.Server {
	t.Helper()

	p := azureprovider.New(config.WithAzureSubscriptions(subID))
	ts := httptest.NewTLSServer(azureserver.NewFromProvider(p))
	t.Cleanup(ts.Close)
	ensureRG(t, ts, subID, "rg1")

	return ts
}

// ensureRG creates a resource group so tests can PUT resources into it. Real
// Azure requires the group to exist first (the emulator enforces this via a
// pre-dispatch gate), so tests must provision it before their resource ops.
func ensureRG(t *testing.T, ts *httptest.Server, sub, rg string) {
	t.Helper()

	url := ts.URL + "/subscriptions/" + sub + "/resourcegroups/" + rg + "?api-version=2021-04-01"

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPut, url,
		strings.NewReader(`{"location":"eastus"}`))
	if err != nil {
		t.Fatalf("ensureRG new request: %v", err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("ensureRG PUT %s: %v", url, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		t.Fatalf("ensureRG %s: unexpected status %d", url, resp.StatusCode)
	}
}

func factoryURL(ts *httptest.Server, rg, name string) string {
	return ts.URL + "/subscriptions/" + subID + "/resourceGroups/" + rg +
		"/providers/Microsoft.DataFactory/factories/" + name + apiVer
}

func do(t *testing.T, ts *httptest.Server, method, url string, body any) (map[string]any, int) {
	t.Helper()

	var reader io.Reader

	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}

		reader = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(context.Background(), method, url, reader)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("do %s %s: %v", method, url, err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)

	out := map[string]any{}
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal response (%d): %v: %s", resp.StatusCode, err, raw)
		}
	}

	return out, resp.StatusCode
}

func props(t *testing.T, body map[string]any) map[string]any {
	t.Helper()

	p, ok := body["properties"].(map[string]any)
	if !ok {
		t.Fatalf("no properties object in %v", body)
	}

	return p
}

func TestCreateGetRoundTrip(t *testing.T) {
	ts := newServer(t)
	url := factoryURL(ts, "rg1", "adf1")

	created, status := do(t, ts, http.MethodPut, url, map[string]any{
		"location": "East US",
		"tags":     map[string]string{"env": "prod"},
		"identity": map[string]any{"type": "SystemAssigned"},
		"properties": map[string]any{
			"publicNetworkAccess": "Disabled",
			"globalParameters": map[string]any{
				"region": map[string]any{"type": "String", "value": "east"},
			},
		},
	})

	if status != http.StatusOK {
		t.Fatalf("PUT status = %d, want 200", status)
	}

	if created["type"] != "Microsoft.DataFactory/factories" {
		t.Errorf("type = %v", created["type"])
	}

	// identity is TOP-LEVEL with computed principalId/tenantId.
	id, ok := created["identity"].(map[string]any)
	if !ok {
		t.Fatalf("identity missing/not top-level: %v", created)
	}

	principal, _ := id["principalId"].(string)
	tenant, _ := id["tenantId"].(string)

	if principal == "" || tenant == "" {
		t.Errorf("computed identity ids missing: %v", id)
	}

	p := props(t, created)
	if p["provisioningState"] != "Succeeded" {
		t.Errorf("provisioningState = %v", p["provisioningState"])
	}

	if p["version"] != "2018-06-01" {
		t.Errorf("version = %v", p["version"])
	}

	if p["createTime"] == nil || p["createTime"] == "" {
		t.Errorf("createTime missing: %v", p["createTime"])
	}

	if p["publicNetworkAccess"] != "Disabled" {
		t.Errorf("publicNetworkAccess = %v, want Disabled (explicit zero must round-trip)", p["publicNetworkAccess"])
	}

	// GET must return identity + createTime byte-stable.
	got, status := do(t, ts, http.MethodGet, url, nil)
	if status != http.StatusOK {
		t.Fatalf("GET status = %d", status)
	}

	gotID := got["identity"].(map[string]any)
	if gotID["principalId"] != principal || gotID["tenantId"] != tenant {
		t.Errorf("identity drifted across GET: %v vs principal=%q tenant=%q", gotID, principal, tenant)
	}

	if props(t, got)["createTime"] != p["createTime"] {
		t.Errorf("createTime drifted: %v != %v", props(t, got)["createTime"], p["createTime"])
	}
}

func TestCreateStableAcrossRepeatedGets(t *testing.T) {
	ts := newServer(t)
	url := factoryURL(ts, "rg1", "adf1")

	do(t, ts, http.MethodPut, url, map[string]any{
		"location": "East US",
		"identity": map[string]any{"type": "SystemAssigned"},
	})

	first, _ := do(t, ts, http.MethodGet, url, nil)
	fp := first["identity"].(map[string]any)["principalId"]
	ct := props(t, first)["createTime"]

	for i := 0; i < 4; i++ {
		got, _ := do(t, ts, http.MethodGet, url, nil)
		if got["identity"].(map[string]any)["principalId"] != fp {
			t.Fatalf("principalId drifted on GET #%d", i)
		}

		if props(t, got)["createTime"] != ct {
			t.Fatalf("createTime drifted on GET #%d", i)
		}
	}
}

func TestUpdateViaPut(t *testing.T) {
	ts := newServer(t)
	url := factoryURL(ts, "rg1", "adf1")

	first, status := do(t, ts, http.MethodPut, url, map[string]any{"location": "East US"})
	if status != http.StatusOK {
		t.Fatalf("create PUT status = %d, want 200", status)
	}

	firstCreate := props(t, first)["createTime"]

	updated, status := do(t, ts, http.MethodPut, url, map[string]any{
		"location":   "East US",
		"tags":       map[string]string{"env": "prod"},
		"properties": map[string]any{"publicNetworkAccess": "Disabled"},
	})
	if status != http.StatusOK {
		t.Fatalf("update PUT status = %d, want 200", status)
	}

	if props(t, updated)["createTime"] != firstCreate {
		t.Errorf("createTime changed on update: %v != %v", props(t, updated)["createTime"], firstCreate)
	}

	if props(t, updated)["publicNetworkAccess"] != "Disabled" {
		t.Errorf("publicNetworkAccess not updated: %v", props(t, updated)["publicNetworkAccess"])
	}
}

func TestPatchReplacesTags(t *testing.T) {
	ts := newServer(t)
	url := factoryURL(ts, "rg1", "adf1")

	do(t, ts, http.MethodPut, url, map[string]any{
		"location": "East US",
		"tags":     map[string]string{"a": "1", "b": "2"},
	})

	patched, status := do(t, ts, http.MethodPatch, url, map[string]any{
		"tags": map[string]string{"c": "3"},
	})
	if status != http.StatusOK {
		t.Fatalf("PATCH status = %d", status)
	}

	tags, _ := patched["tags"].(map[string]any)
	if len(tags) != 1 || tags["c"] != "3" {
		t.Errorf("PATCH should REPLACE tags, got %v", tags)
	}
}

func TestDelete(t *testing.T) {
	ts := newServer(t)
	url := factoryURL(ts, "rg1", "adf1")

	do(t, ts, http.MethodPut, url, map[string]any{"location": "East US"})

	_, status := do(t, ts, http.MethodDelete, url, nil)
	if status != http.StatusOK {
		t.Fatalf("DELETE status = %d, want 200", status)
	}

	_, status = do(t, ts, http.MethodGet, url, nil)
	if status != http.StatusNotFound {
		t.Errorf("GET after delete status = %d, want 404", status)
	}
}

func TestListByResourceGroup(t *testing.T) {
	ts := newServer(t)
	ensureRG(t, ts, subID, "rg2")
	do(t, ts, http.MethodPut, factoryURL(ts, "rg1", "adf1"), map[string]any{"location": "East US"})
	do(t, ts, http.MethodPut, factoryURL(ts, "rg1", "adf2"), map[string]any{"location": "East US"})
	do(t, ts, http.MethodPut, factoryURL(ts, "rg2", "adf3"), map[string]any{"location": "East US"})

	listURL := ts.URL + "/subscriptions/" + subID + "/resourceGroups/rg1" +
		"/providers/Microsoft.DataFactory/factories" + apiVer

	body, status := do(t, ts, http.MethodGet, listURL, nil)
	if status != http.StatusOK {
		t.Fatalf("list status = %d", status)
	}

	values, ok := body["value"].([]any)
	if !ok || len(values) != 2 {
		t.Fatalf("rg1 list = %v, want 2 factories", body["value"])
	}
}

func TestSubResourceDeferred(t *testing.T) {
	ts := newServer(t)
	do(t, ts, http.MethodPut, factoryURL(ts, "rg1", "adf1"), map[string]any{"location": "East US"})

	childURL := ts.URL + "/subscriptions/" + subID + "/resourceGroups/rg1" +
		"/providers/Microsoft.DataFactory/factories/adf1/linkedservices/ls1" + apiVer

	_, status := do(t, ts, http.MethodGet, childURL, nil)
	if status != http.StatusNotFound {
		t.Errorf("child resource status = %d, want 404 (deferred)", status)
	}
}

func TestManagedVirtualNetworksList(t *testing.T) {
	ts := newServer(t)
	do(t, ts, http.MethodPut, factoryURL(ts, "rg1", "adf1"), map[string]any{"location": "East US"})

	vnetURL := ts.URL + "/subscriptions/" + subID + "/resourceGroups/rg1" +
		"/providers/Microsoft.DataFactory/factories/adf1/managedVirtualNetworks" + apiVer

	body, status := do(t, ts, http.MethodGet, vnetURL, nil)
	if status != http.StatusOK {
		t.Fatalf("GET managedVirtualNetworks status = %d, want 200", status)
	}

	vals, ok := body["value"].([]any)
	if !ok || len(vals) != 0 {
		t.Fatalf("managedVirtualNetworks value = %v, want empty list", body["value"])
	}

	_, status = do(t, ts, http.MethodPost, vnetURL, map[string]any{})
	if status != http.StatusMethodNotAllowed {
		t.Errorf("POST managedVirtualNetworks status = %d, want 405", status)
	}

	missingURL := ts.URL + "/subscriptions/" + subID + "/resourceGroups/rg1" +
		"/providers/Microsoft.DataFactory/factories/nope/managedVirtualNetworks" + apiVer
	_, status = do(t, ts, http.MethodGet, missingURL, nil)
	if status != http.StatusNotFound {
		t.Errorf("GET managedVirtualNetworks for missing factory status = %d, want 404", status)
	}
}

func TestDeleteMissingFactoryReturns204(t *testing.T) {
	ts := newServer(t)

	_, status := do(t, ts, http.MethodDelete, factoryURL(ts, "rg1", "missing-adf"), nil)
	if status != http.StatusNoContent {
		t.Fatalf("DELETE missing factory status = %d, want 204", status)
	}
}

func TestFactoryValidationAndImmutableLocation(t *testing.T) {
	ts := newServer(t)

	_, status := do(t, ts, http.MethodPut, factoryURL(ts, "rg1", "ab"), map[string]any{"location": "eastus"})
	if status != http.StatusBadRequest {
		t.Errorf("short factory name status = %d, want 400", status)
	}

	_, status = do(t, ts, http.MethodPut, factoryURL(ts, "rg1", "adf1"), map[string]any{
		"location":   "eastus",
		"properties": map[string]any{"publicNetworkAccess": "Invalid"},
	})
	if status != http.StatusBadRequest {
		t.Errorf("invalid publicNetworkAccess status = %d, want 400", status)
	}

	_, status = do(t, ts, http.MethodPut, factoryURL(ts, "rg1", "adf1"), map[string]any{
		"location": "eastus",
		"identity": map[string]any{"type": "Bogus"},
	})
	if status != http.StatusBadRequest {
		t.Errorf("invalid identity type status = %d, want 400", status)
	}

	_, status = do(t, ts, http.MethodPut, factoryURL(ts, "rg1", "adf1"), map[string]any{"location": "East US"})
	if status != http.StatusCreated && status != http.StatusOK {
		t.Fatalf("initial create status = %d", status)
	}

	// Azure treats "East US" and "eastus" as the same region.
	_, status = do(t, ts, http.MethodPut, factoryURL(ts, "rg1", "adf1"), map[string]any{"location": "eastus"})
	if status != http.StatusOK {
		t.Errorf("equivalent location PUT status = %d, want 200", status)
	}

	// Omitted location must preserve the stored location.
	kept, status := do(t, ts, http.MethodPut, factoryURL(ts, "rg1", "adf1"), map[string]any{
		"tags": map[string]string{"k": "v"},
	})
	if status != http.StatusOK {
		t.Fatalf("PUT without location status = %d, want 200", status)
	}

	if kept["location"] != "eastus" {
		t.Errorf("PUT without location = %v, want eastus", kept["location"])
	}

	_, status = do(t, ts, http.MethodPut, factoryURL(ts, "rg1", "adf1"), map[string]any{"location": "East US"})
	if status != http.StatusOK {
		t.Errorf("same location after omitted-location PUT status = %d, want 200", status)
	}

	errBody, status := do(t, ts, http.MethodPut, factoryURL(ts, "rg1", "adf1"), map[string]any{"location": "westus"})
	if status != http.StatusConflict {
		t.Errorf("location change status = %d, want 409", status)
	}

	errObj, _ := errBody["error"].(map[string]any)
	if errObj["code"] != "InvalidResourceLocation" {
		t.Errorf("location change error code = %v, want InvalidResourceLocation", errObj["code"])
	}
}

func doWithHeaders(
	t *testing.T, ts *httptest.Server, method, url string, body any, headers map[string]string,
) (map[string]any, int, http.Header) {
	t.Helper()

	var reader io.Reader

	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}

		reader = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(context.Background(), method, url, reader)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("do %s %s: %v", method, url, err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)

	out := map[string]any{}
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal response (%d): %v: %s", resp.StatusCode, err, raw)
		}
	}

	return out, resp.StatusCode, resp.Header
}

func assertARMErrorCode(t *testing.T, body map[string]any, wantCode string) {
	t.Helper()

	errObj, ok := body["error"].(map[string]any)
	if !ok {
		t.Fatalf("expected error envelope, got %+v", body)
	}

	if got, _ := errObj["code"].(string); got != wantCode {
		t.Fatalf("error.code = %q, want %q (body=%+v)", got, wantCode, body)
	}
}

func TestPatchPublicNetworkAccessAndIfMatch(t *testing.T) {
	ts := newServer(t)
	url := factoryURL(ts, "rg1", "adf-etag")

	created, status, hdr := doWithHeaders(t, ts, http.MethodPut, url, map[string]any{"location": "eastus"}, nil)
	if status != http.StatusOK {
		t.Fatalf("create PUT status = %d, want 200", status)
	}

	etag1, _ := created["eTag"].(string)
	if etag1 == "" || hdr.Get("ETag") != etag1 {
		t.Fatalf("create eTag=%q header=%q, want matching non-empty values", etag1, hdr.Get("ETag"))
	}

	// If-Match on a missing factory PUT or PATCH returns 412 PreconditionFailed.
	body, status, _ := doWithHeaders(t, ts, http.MethodPut, factoryURL(ts, "rg1", "missing-ifmatch"),
		map[string]any{"location": "eastus"}, map[string]string{"If-Match": etag1})
	if status != http.StatusPreconditionFailed {
		t.Fatalf("PUT If-Match on missing factory status = %d, want 412", status)
	}

	assertARMErrorCode(t, body, "PreconditionFailed")

	body, status, _ = doWithHeaders(t, ts, http.MethodPatch, factoryURL(ts, "rg1", "missing-ifmatch"),
		map[string]any{"tags": map[string]any{"a": "b"}}, map[string]string{"If-Match": etag1})
	if status != http.StatusPreconditionFailed {
		t.Fatalf("PATCH If-Match on missing factory status = %d, want 412", status)
	}

	assertARMErrorCode(t, body, "PreconditionFailed")

	// PATCH with stale If-Match returns 412 PreconditionFailed and leaves state unchanged.
	body, status, _ = doWithHeaders(t, ts, http.MethodPatch, url, map[string]any{
		"properties": map[string]any{"publicNetworkAccess": "Disabled"},
	}, map[string]string{"If-Match": `"stale"`})
	if status != http.StatusPreconditionFailed {
		t.Fatalf("PATCH stale If-Match status = %d, want 412", status)
	}

	assertARMErrorCode(t, body, "PreconditionFailed")

	// PATCH with invalid or non-string publicNetworkAccess returns 400 InvalidParameter.
	for _, val := range []any{"", "Bogus", 123} {
		body, status, _ = doWithHeaders(t, ts, http.MethodPatch, url, map[string]any{
			"properties": map[string]any{"publicNetworkAccess": val},
		}, nil)
		if status != http.StatusBadRequest {
			t.Errorf("PATCH publicNetworkAccess=%v status = %d, want 400", val, status)
		}

		assertARMErrorCode(t, body, "InvalidParameter")
	}

	// PATCH with matching If-Match updates publicNetworkAccess and advances eTag.
	patched, status, hdr := doWithHeaders(t, ts, http.MethodPatch, url, map[string]any{
		"properties": map[string]any{"publicNetworkAccess": "Disabled"},
	}, map[string]string{"If-Match": etag1})
	if status != http.StatusOK {
		t.Fatalf("PATCH matching If-Match status = %d, want 200", status)
	}

	if props(t, patched)["publicNetworkAccess"] != "Disabled" {
		t.Fatalf("PATCH publicNetworkAccess = %v, want Disabled", props(t, patched)["publicNetworkAccess"])
	}

	etag2, _ := patched["eTag"].(string)
	if etag2 == "" || etag2 == etag1 || hdr.Get("ETag") != etag2 {
		t.Fatalf("PATCH eTag did not advance: etag1=%q etag2=%q header=%q", etag1, etag2, hdr.Get("ETag"))
	}

	got, status, hdr := doWithHeaders(t, ts, http.MethodGet, url, nil, nil)
	if status != http.StatusOK || got["eTag"] != etag2 || hdr.Get("ETag") != etag2 {
		t.Fatalf("GET after PATCH: status=%d eTag=%v header=%q want %q", status, got["eTag"], hdr.Get("ETag"), etag2)
	}

	// PUT with stale If-Match returns 412 PreconditionFailed; PUT with If-Match: * succeeds and rotates eTag.
	body, status, _ = doWithHeaders(t, ts, http.MethodPut, url, map[string]any{"location": "eastus"},
		map[string]string{"If-Match": etag1})
	if status != http.StatusPreconditionFailed {
		t.Fatalf("PUT stale If-Match status = %d, want 412", status)
	}

	assertARMErrorCode(t, body, "PreconditionFailed")

	updated, status, hdr := doWithHeaders(t, ts, http.MethodPut, url, map[string]any{
		"location": "eastus", "properties": map[string]any{"publicNetworkAccess": "Enabled"},
	}, map[string]string{"If-Match": "*"})
	if status != http.StatusOK {
		t.Fatalf("PUT If-Match * status = %d, want 200", status)
	}

	etag3, _ := updated["eTag"].(string)
	if etag3 == "" || etag3 == etag2 || hdr.Get("ETag") != etag3 {
		t.Fatalf("PUT eTag did not advance: etag2=%q etag3=%q header=%q", etag2, etag3, hdr.Get("ETag"))
	}
}

func TestListOperations(t *testing.T) {
	ts := newServer(t)

	body, status := do(t, ts, http.MethodGet, ts.URL+"/providers/Microsoft.DataFactory/operations"+apiVer, nil)
	if status != http.StatusOK {
		t.Fatalf("GET operations status = %d body=%v, want 200", status, body)
	}

	raw, ok := body["value"].([]any)
	if !ok || len(raw) == 0 {
		t.Fatalf("GET operations value = %#v, want non-empty array", body["value"])
	}

	seen := make(map[string]bool, len(raw))
	for i, item := range raw {
		entry, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("value[%d] not an object: %#v", i, item)
		}

		name, _ := entry["name"].(string)
		if !strings.HasPrefix(name, "Microsoft.DataFactory/") {
			t.Errorf("value[%d].name = %q, want Microsoft.DataFactory/ prefix", i, name)
		}

		display, ok := entry["display"].(map[string]any)
		if !ok || display["provider"] != "Microsoft.DataFactory" || display["operation"] == "" || display["resource"] == "" {
			t.Errorf("value[%d].display incomplete: %#v", i, entry["display"])
		}

		seen[name] = true
	}

	for _, want := range []string{"Microsoft.DataFactory/operations/read", "Microsoft.DataFactory/factories/read", "Microsoft.DataFactory/factories/write"} {
		if !seen[want] {
			t.Errorf("operations catalog missing %q", want)
		}
	}

	if _, status := do(t, ts, http.MethodPost, ts.URL+"/providers/Microsoft.DataFactory/operations"+apiVer, nil); status != http.StatusMethodNotAllowed {
		t.Errorf("POST operations status = %d, want 405", status)
	}

	errBody, status := do(t, ts, http.MethodGet, ts.URL+"/providers/Microsoft.DataFactory/operations", nil)
	if status != http.StatusBadRequest {
		t.Errorf("GET operations without api-version status = %d body=%v, want 400", status, errBody)
	}

	errObj, _ := errBody["error"].(map[string]any)
	if errObj["code"] != "MissingApiVersionParameter" {
		t.Errorf("missing api-version error code = %v, want MissingApiVersionParameter", errObj["code"])
	}
}
