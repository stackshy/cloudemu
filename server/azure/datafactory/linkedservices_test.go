package datafactory_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func linkedServiceURL(ts *httptest.Server, rg, factory, name string) string {
	base := ts.URL + "/subscriptions/" + subID + "/resourceGroups/" + rg +
		"/providers/Microsoft.DataFactory/factories/" + factory + "/linkedServices"
	if name == "" {
		return base + apiVer
	}

	return base + "/" + name + apiVer
}

func doLS(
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

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}

	out := map[string]any{}
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal response (%d): %v: %s", resp.StatusCode, err, raw)
		}
	}

	return out, resp.StatusCode, resp.Header
}

func TestLinkedServicesHTTPRoundTrip(t *testing.T) {
	ts := newServer(t)
	do(t, ts, http.MethodPut, factoryURL(ts, "rg1", "adf1"), map[string]any{"location": "eastus"})

	// Missing parent factory -> 404.
	if _, status, _ := doLS(t, ts, http.MethodGet, linkedServiceURL(ts, "rg1", "nope", "ls1"), nil, nil); status != http.StatusNotFound {
		t.Fatalf("GET under missing factory status = %d, want 404", status)
	}

	// PUT creates with lowercase etag field and ETag response header.
	created, status, hdr := doLS(t, ts, http.MethodPut, linkedServiceURL(ts, "rg1", "adf1", "ls1"), map[string]any{
		"properties": map[string]any{
			"type":           "AzureBlobStorage",
			"typeProperties": map[string]any{"serviceEndpoint": "https://acct.blob.core.windows.net"},
		},
	}, nil)
	if status != http.StatusOK {
		t.Fatalf("PUT linked service status = %d body=%v, want 200", status, created)
	}

	etag1, _ := created["etag"].(string)
	if etag1 == "" || hdr.Get("ETag") != etag1 {
		t.Fatalf("expected matching lowercase etag and ETag header, body=%v header=%q", created, hdr.Get("ETag"))
	}

	if _, hasCamel := created["eTag"]; hasCamel {
		t.Fatalf("linked service must use lowercase etag per ADF spec, got %v", created)
	}

	if created["type"] != "Microsoft.DataFactory/factories/linkedservices" {
		t.Fatalf("type = %v, want Microsoft.DataFactory/factories/linkedservices", created["type"])
	}

	// GET with matching If-None-Match returns 304 Not Modified with ETag header.
	_, status, hdr = doLS(t, ts, http.MethodGet, linkedServiceURL(ts, "rg1", "adf1", "ls1"), nil, map[string]string{
		"If-None-Match": "W/" + etag1,
	})
	if status != http.StatusNotModified || hdr.Get("ETag") != etag1 {
		t.Fatalf("GET matching If-None-Match: status=%d header=%q want 304 %q", status, hdr.Get("ETag"), etag1)
	}

	// GET with stale If-None-Match returns 200 with body.
	got, status, _ := doLS(t, ts, http.MethodGet, linkedServiceURL(ts, "rg1", "adf1", "ls1"), nil, map[string]string{
		"If-None-Match": `"other"`,
	})
	if status != http.StatusOK || got["etag"] != etag1 {
		t.Fatalf("GET stale If-None-Match: status=%d body=%v", status, got)
	}

	// PUT with stale If-Match returns 412 PreconditionFailed.
	errBody, status, _ := doLS(t, ts, http.MethodPut, linkedServiceURL(ts, "rg1", "adf1", "ls1"), map[string]any{
		"properties": map[string]any{"type": "AzureSqlDatabase"},
	}, map[string]string{"If-Match": `"stale"`})
	if status != http.StatusPreconditionFailed {
		t.Fatalf("PUT stale If-Match status = %d body=%v, want 412", status, errBody)
	}

	// PUT with matching If-Match updates and rotates etag.
	updated, status, hdr := doLS(t, ts, http.MethodPut, linkedServiceURL(ts, "rg1", "adf1", "ls1"), map[string]any{
		"properties": map[string]any{"type": "AzureSqlDatabase"},
	}, map[string]string{"If-Match": etag1})
	if status != http.StatusOK {
		t.Fatalf("PUT matching If-Match status = %d body=%v, want 200", status, updated)
	}

	etag2, _ := updated["etag"].(string)
	if etag2 == "" || etag2 == etag1 || hdr.Get("ETag") != etag2 {
		t.Fatalf("etag did not rotate: etag1=%q etag2=%q header=%q", etag1, etag2, hdr.Get("ETag"))
	}

	// List returns the linked service.
	list, status, _ := doLS(t, ts, http.MethodGet, linkedServiceURL(ts, "rg1", "adf1", ""), nil, nil)
	if status != http.StatusOK {
		t.Fatalf("LIST status = %d, want 200", status)
	}

	vals, ok := list["value"].([]any)
	if !ok || len(vals) != 1 {
		t.Fatalf("LIST value = %#v, want 1 item", list["value"])
	}

	// Invalid name and missing properties.type return 400.
	if _, status, _ := doLS(t, ts, http.MethodPut, linkedServiceURL(ts, "rg1", "adf1", "-bad"), map[string]any{
		"properties": map[string]any{"type": "AzureBlobStorage"},
	}, nil); status != http.StatusBadRequest {
		t.Errorf("invalid name status = %d, want 400", status)
	}

	if _, status, _ := doLS(t, ts, http.MethodPut, linkedServiceURL(ts, "rg1", "adf1", "ls2"), map[string]any{
		"properties": map[string]any{},
	}, nil); status != http.StatusBadRequest {
		t.Errorf("missing properties.type status = %d, want 400", status)
	}

	// Invalid methods return 405; deeper child path is rejected.
	if _, status, _ := doLS(t, ts, http.MethodPost, linkedServiceURL(ts, "rg1", "adf1", ""), map[string]any{}, nil); status != http.StatusMethodNotAllowed {
		t.Errorf("POST collection status = %d, want 405", status)
	}

	if _, status, _ := doLS(t, ts, http.MethodPatch, linkedServiceURL(ts, "rg1", "adf1", "ls1"), map[string]any{}, nil); status != http.StatusMethodNotAllowed {
		t.Errorf("PATCH item status = %d, want 405", status)
	}

	deepURL := ts.URL + "/subscriptions/" + subID + "/resourceGroups/rg1" +
		"/providers/Microsoft.DataFactory/factories/adf1/linkedServices/ls1/extra" + apiVer
	if _, status, _ := doLS(t, ts, http.MethodGet, deepURL, nil, nil); status != http.StatusNotFound {
		t.Errorf("deep path status = %d, want 404", status)
	}

	// DELETE existing -> 200, DELETE absent -> 204.
	if _, status, _ := doLS(t, ts, http.MethodDelete, linkedServiceURL(ts, "rg1", "adf1", "ls1"), nil, nil); status != http.StatusOK {
		t.Fatalf("DELETE existing status = %d, want 200", status)
	}

	if _, status, _ := doLS(t, ts, http.MethodDelete, linkedServiceURL(ts, "rg1", "adf1", "ls1"), nil, nil); status != http.StatusNoContent {
		t.Fatalf("DELETE absent status = %d, want 204", status)
	}

	// Factory delete cascades linked services.
	if _, status, _ := doLS(t, ts, http.MethodPut, linkedServiceURL(ts, "rg1", "adf1", "ls-cascade"), map[string]any{
		"properties": map[string]any{"type": "AzureBlobStorage"},
	}, nil); status != http.StatusOK {
		t.Fatalf("PUT ls-cascade status = %d, want 200", status)
	}

	if _, status := do(t, ts, http.MethodDelete, factoryURL(ts, "rg1", "adf1"), nil); status != http.StatusOK {
		t.Fatalf("DELETE factory status = %d, want 200", status)
	}

	do(t, ts, http.MethodPut, factoryURL(ts, "rg1", "adf1"), map[string]any{"location": "eastus"})

	list, status, _ = doLS(t, ts, http.MethodGet, linkedServiceURL(ts, "rg1", "adf1", ""), nil, nil)
	if status != http.StatusOK {
		t.Fatalf("LIST after recreate status = %d, want 200", status)
	}

	if vals, ok := list["value"].([]any); !ok || len(vals) != 0 {
		t.Fatalf("expected cascaded empty list, got %#v", list["value"])
	}
}

func TestLinkedServicesSecureStringAndRepeatedHeaders(t *testing.T) {
	ts := newServer(t)
	do(t, ts, http.MethodPut, factoryURL(ts, "rg1", "adf1"), map[string]any{"location": "eastus"})

	created, status, _ := doLS(t, ts, http.MethodPut, linkedServiceURL(ts, "rg1", "adf1", "ls-sec"), map[string]any{
		"properties": map[string]any{
			"type": "AzureBlobStorage",
			"typeProperties": map[string]any{
				"connectionString": map[string]any{"type": "SecureString", "value": "my-secret"},
			},
		},
	}, nil)
	if status != http.StatusOK {
		t.Fatalf("PUT status = %d body=%v, want 200", status, created)
	}

	etag1, _ := created["etag"].(string)

	// GET masks SecureString value.
	got, status, _ := doLS(t, ts, http.MethodGet, linkedServiceURL(ts, "rg1", "adf1", "ls-sec"), nil, nil)
	if status != http.StatusOK {
		t.Fatalf("GET status = %d, want 200", status)
	}

	tp, _ := props(t, got)["typeProperties"].(map[string]any)
	cs, _ := tp["connectionString"].(map[string]any)
	if cs["value"] != "**********" {
		t.Fatalf("GET exposed unmasked SecureString: %#v", cs)
	}

	// LIST masks SecureString value.
	list, status, _ := doLS(t, ts, http.MethodGet, linkedServiceURL(ts, "rg1", "adf1", ""), nil, nil)
	if status != http.StatusOK {
		t.Fatalf("LIST status = %d, want 200", status)
	}

	vals, _ := list["value"].([]any)
	if len(vals) != 1 {
		t.Fatalf("LIST len = %d, want 1", len(vals))
	}

	item, _ := vals[0].(map[string]any)
	listTP, _ := props(t, item)["typeProperties"].(map[string]any)
	listCS, _ := listTP["connectionString"].(map[string]any)
	if listCS["value"] != "**********" {
		t.Fatalf("LIST exposed unmasked SecureString: %#v", listCS)
	}

	// Repeated If-None-Match header lines combine per RFC 9110 §5.2.
	reqGet, err := http.NewRequestWithContext(context.Background(), http.MethodGet, linkedServiceURL(ts, "rg1", "adf1", "ls-sec"), nil)
	if err != nil {
		t.Fatalf("new GET: %v", err)
	}

	reqGet.Header.Add("If-None-Match", `"stale"`)
	reqGet.Header.Add("If-None-Match", etag1)

	respGet, err := ts.Client().Do(reqGet)
	if err != nil {
		t.Fatalf("GET repeated If-None-Match: %v", err)
	}
	_ = respGet.Body.Close()

	if respGet.StatusCode != http.StatusNotModified {
		t.Fatalf("GET repeated If-None-Match status = %d, want 304", respGet.StatusCode)
	}

	// Repeated If-Match header lines combine per RFC 9110 §5.2.
	payload := []byte(`{"properties":{"type":"AzureSqlDatabase"}}`)
	reqPut, err := http.NewRequestWithContext(
		context.Background(), http.MethodPut, linkedServiceURL(ts, "rg1", "adf1", "ls-sec"), bytes.NewReader(payload),
	)
	if err != nil {
		t.Fatalf("new PUT: %v", err)
	}

	reqPut.Header.Set("Content-Type", "application/json")
	reqPut.Header.Add("If-Match", `"stale"`)
	reqPut.Header.Add("If-Match", etag1)

	respPut, err := ts.Client().Do(reqPut)
	if err != nil {
		t.Fatalf("PUT repeated If-Match: %v", err)
	}

	putBody := map[string]any{}
	decErr := json.NewDecoder(respPut.Body).Decode(&putBody)
	_ = respPut.Body.Close()

	if decErr != nil {
		t.Fatalf("decode PUT repeated If-Match response: %v", decErr)
	}

	if respPut.StatusCode != http.StatusOK {
		t.Fatalf("PUT repeated If-Match status = %d, want 200", respPut.StatusCode)
	}

	putProps, _ := putBody["properties"].(map[string]any)
	if putProps["type"] != "AzureSqlDatabase" {
		t.Fatalf("PUT repeated If-Match properties.type = %#v, want AzureSqlDatabase", putProps["type"])
	}

	etag2 := respPut.Header.Get("ETag")
	if etag2 == "" || etag2 == etag1 || putBody["etag"] != etag2 {
		t.Fatalf("PUT repeated If-Match etag mismatch: header=%q body=%#v prev=%q", etag2, putBody["etag"], etag1)
	}

	getBody, getStatus, getHdr := doLS(t, ts, http.MethodGet, linkedServiceURL(ts, "rg1", "adf1", "ls-sec"), nil, nil)
	if getStatus != http.StatusOK {
		t.Fatalf("follow-up GET status = %d, want 200", getStatus)
	}

	getProps, _ := getBody["properties"].(map[string]any)
	if getProps["type"] != "AzureSqlDatabase" || getBody["etag"] != etag2 || getHdr.Get("ETag") != etag2 {
		t.Fatalf("follow-up GET mismatch: props=%#v bodyEtag=%#v hdrEtag=%q wantEtag=%q",
			getProps, getBody["etag"], getHdr.Get("ETag"), etag2)
	}
}
