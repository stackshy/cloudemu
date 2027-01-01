package datafactory_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func datasetURL(ts *httptest.Server, rg, factory, name string) string {
	base := ts.URL + "/subscriptions/" + subID + "/resourceGroups/" + rg +
		"/providers/Microsoft.DataFactory/factories/" + factory + "/datasets"
	if name == "" {
		return base + apiVer
	}

	return base + "/" + name + apiVer
}

func dsPayload(typ, lsRef string) map[string]any {
	return map[string]any{
		"properties": map[string]any{
			"type": typ,
			"linkedServiceName": map[string]any{
				"type":          "LinkedServiceReference",
				"referenceName": lsRef,
			},
		},
	}
}

func TestDatasetsCRUDAndReferenceIntegrity(t *testing.T) {
	ts := newServer(t)
	do(t, ts, http.MethodPut, factoryURL(ts, "rg1", "adf1"), map[string]any{"location": "eastus"})
	doLS(t, ts, http.MethodPut, linkedServiceURL(ts, "rg1", "adf1", "ls1"), map[string]any{
		"properties": map[string]any{"type": "AzureBlobStorage"},
	}, nil)

	// Missing factory returns 404.
	if _, status, _ := doLS(t, ts, http.MethodPut, datasetURL(ts, "rg1", "nope", "ds1"),
		dsPayload("DelimitedText", "ls1"), nil); status != http.StatusNotFound {
		t.Fatalf("PUT missing factory status = %d, want 404", status)
	}

	// Validation errors return 400.
	badCases := []struct {
		name string
		url  string
		body any
	}{
		{"bad name", datasetURL(ts, "rg1", "adf1", "-bad"), dsPayload("DelimitedText", "ls1")},
		{"missing type", datasetURL(ts, "rg1", "adf1", "ds1"), map[string]any{"properties": map[string]any{"linkedServiceName": map[string]any{"type": "LinkedServiceReference", "referenceName": "ls1"}}}},
		{"missing linkedServiceName", datasetURL(ts, "rg1", "adf1", "ds1"), map[string]any{"properties": map[string]any{"type": "DelimitedText"}}},
		{"wrong ref type", datasetURL(ts, "rg1", "adf1", "ds1"), map[string]any{"properties": map[string]any{"type": "DelimitedText", "linkedServiceName": map[string]any{"type": "BadRef", "referenceName": "ls1"}}}},
		{"nonexistent linked service", datasetURL(ts, "rg1", "adf1", "ds1"), dsPayload("DelimitedText", "missing-ls")},
	}

	for _, tc := range badCases {
		if _, status, _ := doLS(t, ts, http.MethodPut, tc.url, tc.body, nil); status != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", tc.name, status)
		}
	}

	// Create two datasets and check lowercase etag + ETag header + type.
	createdB, status, hdrB := doLS(t, ts, http.MethodPut, datasetURL(ts, "rg1", "adf1", "ds-b"),
		dsPayload("DelimitedText", "ls1"), nil)
	if status != http.StatusOK {
		t.Fatalf("PUT ds-b status = %d, want 200", status)
	}

	etagB, _ := createdB["etag"].(string)
	if etagB == "" || hdrB.Get("ETag") != etagB {
		t.Fatalf("etag mismatch: body=%q header=%q", etagB, hdrB.Get("ETag"))
	}

	if createdB["type"] != "Microsoft.DataFactory/factories/datasets" {
		t.Fatalf("unexpected type: %v", createdB["type"])
	}

	if _, status, _ := doLS(t, ts, http.MethodPut, datasetURL(ts, "rg1", "adf1", "ds-a"),
		dsPayload("AzureSqlTable", "ls1"), nil); status != http.StatusOK {
		t.Fatalf("PUT ds-a status = %d, want 200", status)
	}

	got, status, hdrGet := doLS(t, ts, http.MethodGet, datasetURL(ts, "rg1", "adf1", "ds-b"), nil, nil)
	if status != http.StatusOK || got["etag"] != etagB || hdrGet.Get("ETag") != etagB {
		t.Fatalf("GET ds-b: status=%d body=%+v header=%q", status, got, hdrGet.Get("ETag"))
	}

	// List returns sorted entries.
	list, status, _ := doLS(t, ts, http.MethodGet, datasetURL(ts, "rg1", "adf1", ""), nil, nil)
	if status != http.StatusOK {
		t.Fatalf("LIST status = %d, want 200", status)
	}

	vals, _ := list["value"].([]any)
	if len(vals) != 2 || vals[0].(map[string]any)["name"] != "ds-a" || vals[1].(map[string]any)["name"] != "ds-b" {
		t.Fatalf("LIST unexpected value: %#v", list["value"])
	}

	// Deleting ls1 while referenced by datasets returns 409 Conflict.
	if _, status, _ := doLS(t, ts, http.MethodDelete, linkedServiceURL(ts, "rg1", "adf1", "ls1"),
		nil, nil); status != http.StatusConflict {
		t.Fatalf("DELETE referenced linked service status = %d, want 409", status)
	}

	// Method-not-allowed and too-deep path checks.
	if _, status, _ := doLS(t, ts, http.MethodPost, datasetURL(ts, "rg1", "adf1", ""),
		map[string]any{}, nil); status != http.StatusMethodNotAllowed {
		t.Errorf("POST datasets collection status = %d, want 405", status)
	}

	if _, status, _ := doLS(t, ts, http.MethodPatch, datasetURL(ts, "rg1", "adf1", "ds-a"),
		map[string]any{}, nil); status != http.StatusMethodNotAllowed {
		t.Errorf("PATCH dataset status = %d, want 405", status)
	}

	deepURL := ts.URL + "/subscriptions/" + subID + "/resourceGroups/rg1" +
		"/providers/Microsoft.DataFactory/factories/adf1/datasets/ds-a/extra" + apiVer
	if _, status, _ := doLS(t, ts, http.MethodGet, deepURL, nil, nil); status != http.StatusNotFound {
		t.Errorf("too-deep dataset path status = %d, want 404", status)
	}

	// Delete existing returns 200; deleting again returns 204.
	if _, status, _ := doLS(t, ts, http.MethodDelete, datasetURL(ts, "rg1", "adf1", "ds-a"),
		nil, nil); status != http.StatusOK {
		t.Fatalf("first DELETE ds-a status = %d, want 200", status)
	}

	if _, status, _ := doLS(t, ts, http.MethodDelete, datasetURL(ts, "rg1", "adf1", "ds-a"),
		nil, nil); status != http.StatusNoContent {
		t.Fatalf("second DELETE ds-a status = %d, want 204", status)
	}

	if _, status, _ := doLS(t, ts, http.MethodDelete, datasetURL(ts, "rg1", "adf1", "ds-b"),
		nil, nil); status != http.StatusOK {
		t.Fatalf("DELETE ds-b status = %d, want 200", status)
	}

	// Once datasets are gone, ls1 can be deleted.
	if _, status, _ := doLS(t, ts, http.MethodDelete, linkedServiceURL(ts, "rg1", "adf1", "ls1"),
		nil, nil); status != http.StatusOK {
		t.Fatalf("DELETE unreferenced ls1 status = %d, want 200", status)
	}
}

func TestDatasetsConditionalsMaskingAndCascade(t *testing.T) {
	ts := newServer(t)
	do(t, ts, http.MethodPut, factoryURL(ts, "rg1", "adf1"), map[string]any{"location": "eastus"})
	doLS(t, ts, http.MethodPut, linkedServiceURL(ts, "rg1", "adf1", "ls1"), map[string]any{
		"properties": map[string]any{"type": "AzureBlobStorage"},
	}, nil)

	// If-Match on missing dataset returns 412.
	if _, status, _ := doLS(t, ts, http.MethodPut, datasetURL(ts, "rg1", "adf1", "ds-sec"),
		dsPayload("DelimitedText", "ls1"), map[string]string{"If-Match": "*"}); status != http.StatusPreconditionFailed {
		t.Fatalf("If-Match on missing dataset status = %d, want 412", status)
	}

	created, status, hdr := doLS(t, ts, http.MethodPut, datasetURL(ts, "rg1", "adf1", "ds-sec"), map[string]any{
		"properties": map[string]any{
			"type": "DelimitedText",
			"linkedServiceName": map[string]any{
				"type": "LinkedServiceReference", "referenceName": "ls1",
			},
			"typeProperties": map[string]any{
				"password": map[string]any{"type": "SecureString", "value": "ds-secret"},
			},
		},
	}, nil)
	if status != http.StatusOK {
		t.Fatalf("PUT ds-sec status = %d, want 200", status)
	}

	etag1 := hdr.Get("ETag")
	if etag1 == "" || created["etag"] != etag1 {
		t.Fatalf("create ETag mismatch: body=%#v hdr=%q", created["etag"], etag1)
	}

	// GET and LIST mask SecureString values.
	got, status, _ := doLS(t, ts, http.MethodGet, datasetURL(ts, "rg1", "adf1", "ds-sec"), nil, nil)
	if status != http.StatusOK {
		t.Fatalf("GET ds-sec status = %d, want 200", status)
	}

	gotTP, _ := got["properties"].(map[string]any)["typeProperties"].(map[string]any)
	gotPW, _ := gotTP["password"].(map[string]any)
	if gotPW["value"] != "**********" {
		t.Fatalf("GET exposed unmasked SecureString: %#v", gotPW)
	}

	list, status, _ := doLS(t, ts, http.MethodGet, datasetURL(ts, "rg1", "adf1", ""), nil, nil)
	if status != http.StatusOK {
		t.Fatalf("LIST status = %d, want 200", status)
	}

	item := list["value"].([]any)[0].(map[string]any)
	listTP, _ := item["properties"].(map[string]any)["typeProperties"].(map[string]any)
	listPW, _ := listTP["password"].(map[string]any)
	if listPW["value"] != "**********" {
		t.Fatalf("LIST exposed unmasked SecureString: %#v", listPW)
	}

	// Stale and weak If-Match fail with 412.
	for _, cond := range []string{`"stale"`, "W/" + etag1} {
		if _, status, _ := doLS(t, ts, http.MethodPut, datasetURL(ts, "rg1", "adf1", "ds-sec"),
			dsPayload("AzureSqlTable", "ls1"), map[string]string{"If-Match": cond}); status != http.StatusPreconditionFailed {
			t.Errorf("PUT If-Match=%q status = %d, want 412", cond, status)
		}
	}

	// Conditional GET If-None-Match returns 304 with ETag header.
	for _, cond := range []string{etag1, "W/" + etag1, "*"} {
		body, status, getHdr := doLS(t, ts, http.MethodGet, datasetURL(ts, "rg1", "adf1", "ds-sec"),
			nil, map[string]string{"If-None-Match": cond})
		if status != http.StatusNotModified || len(body) != 0 || getHdr.Get("ETag") != etag1 {
			t.Errorf("GET If-None-Match=%q: status=%d body=%+v hdr=%q", cond, status, body, getHdr.Get("ETag"))
		}
	}

	// Repeated If-None-Match header lines combine per RFC 9110 §5.2.
	reqGet, err := http.NewRequestWithContext(context.Background(), http.MethodGet, datasetURL(ts, "rg1", "adf1", "ds-sec"), nil)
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

	if respGet.StatusCode != http.StatusNotModified || respGet.Header.Get("ETag") != etag1 {
		t.Fatalf("GET repeated If-None-Match: status=%d etag=%q", respGet.StatusCode, respGet.Header.Get("ETag"))
	}

	// Repeated If-Match header lines combine per RFC 9110 §5.2.
	payload := []byte(`{"properties":{"type":"AzureSqlTable","linkedServiceName":{"type":"LinkedServiceReference","referenceName":"ls1"}}}`)
	reqPut, err := http.NewRequestWithContext(
		context.Background(), http.MethodPut, datasetURL(ts, "rg1", "adf1", "ds-sec"), bytes.NewReader(payload),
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
	if putProps["type"] != "AzureSqlTable" {
		t.Fatalf("PUT repeated If-Match properties.type = %#v, want AzureSqlTable", putProps["type"])
	}

	etag2 := respPut.Header.Get("ETag")
	if etag2 == "" || etag2 == etag1 || putBody["etag"] != etag2 {
		t.Fatalf("PUT repeated If-Match etag mismatch: header=%q body=%#v prev=%q", etag2, putBody["etag"], etag1)
	}

	getBody, getStatus, getHdr := doLS(t, ts, http.MethodGet, datasetURL(ts, "rg1", "adf1", "ds-sec"), nil, nil)
	if getStatus != http.StatusOK {
		t.Fatalf("follow-up GET status = %d, want 200", getStatus)
	}

	getProps, _ := getBody["properties"].(map[string]any)
	if getProps["type"] != "AzureSqlTable" || getBody["etag"] != etag2 || getHdr.Get("ETag") != etag2 {
		t.Fatalf("follow-up GET mismatch: props=%#v bodyEtag=%#v hdrEtag=%q wantEtag=%q",
			getProps, getBody["etag"], getHdr.Get("ETag"), etag2)
	}

	// DELETE factory cascades both datasets and linked services even while referenced.
	if _, status := do(t, ts, http.MethodDelete, factoryURL(ts, "rg1", "adf1"), nil); status != http.StatusOK {
		t.Fatalf("DELETE factory status = %d, want 200", status)
	}

	do(t, ts, http.MethodPut, factoryURL(ts, "rg1", "adf1"), map[string]any{"location": "eastus"})

	recreatedList, status, _ := doLS(t, ts, http.MethodGet, datasetURL(ts, "rg1", "adf1", ""), nil, nil)
	if status != http.StatusOK {
		t.Fatalf("LIST after recreate status = %d, want 200", status)
	}

	if vals, _ := recreatedList["value"].([]any); len(vals) != 0 {
		t.Fatalf("expected empty datasets list after factory cascade, got %#v", vals)
	}
}
