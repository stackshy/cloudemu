package webpubsub_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/azure/webpubsub"
	webpubsubsrv "github.com/stackshy/cloudemu/v2/server/azure/webpubsub"
)

const (
	apiVer   = "?api-version=2024-03-01"
	basePath = "/subscriptions/sub1/resourceGroups/rg1/providers/Microsoft.SignalRService/webPubSub/"
)

type wireResp struct {
	ID       string            `json:"id"`
	Name     string            `json:"name"`
	Type     string            `json:"type"`
	Location string            `json:"location"`
	Kind     string            `json:"kind"`
	Tags     map[string]string `json:"tags"`
	Sku      *struct {
		Name     string `json:"name"`
		Tier     string `json:"tier"`
		Size     string `json:"size"`
		Capacity int    `json:"capacity"`
	} `json:"sku"`
	Identity *struct {
		Type        string `json:"type"`
		PrincipalID string `json:"principalId"`
		TenantID    string `json:"tenantId"`
	} `json:"identity"`
	Properties struct {
		ProvisioningState string `json:"provisioningState"`
		HostName          string `json:"hostName"`
		ExternalIP        string `json:"externalIP"`
		PublicPort        int    `json:"publicPort"`
		ServerPort        int    `json:"serverPort"`
		Version           string `json:"version"`
		LiveTrace         *struct {
			Enabled    string `json:"enabled"`
			Categories []struct {
				Name    string `json:"name"`
				Enabled string `json:"enabled"`
			} `json:"categories"`
		} `json:"liveTraceConfiguration"`
	} `json:"properties"`
}

type keysResp struct {
	PrimaryKey                string `json:"primaryKey"`
	SecondaryKey              string `json:"secondaryKey"`
	PrimaryConnectionString   string `json:"primaryConnectionString"`
	SecondaryConnectionString string `json:"secondaryConnectionString"`
}

func newServer(t *testing.T) *httptest.Server {
	t.Helper()

	mock := webpubsub.New(config.NewOptions())
	h := webpubsubsrv.New(mock)
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	return srv
}

func do(t *testing.T, srv *httptest.Server, method, path, body string) (int, []byte) {
	t.Helper()

	var rdr io.Reader
	if body != "" {
		rdr = bytes.NewBufferString(body)
	}

	req, err := http.NewRequestWithContext(context.Background(), method, srv.URL+path, rdr)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, _ := io.ReadAll(resp.Body)

	return resp.StatusCode, raw
}

func decode(t *testing.T, raw []byte) wireResp {
	t.Helper()

	var out wireResp
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal: %v (%s)", err, raw)
	}

	return out
}

const createBody = `{
	"location": "East US",
	"tags": {"env": "dev"},
	"sku": {"name": "Standard_S1", "capacity": 1},
	"identity": {"type": "SystemAssigned"},
	"properties": {
		"liveTraceConfiguration": {
			"enabled": "true",
			"categories": [{"name": "ConnectivityLogs", "enabled": "true"}]
		}
	}
}`

func TestWireCreateAndComputedFields(t *testing.T) {
	srv := newServer(t)
	path := basePath + "wps1" + apiVer

	code, raw := do(t, srv, http.MethodPut, path, createBody)
	if code != http.StatusCreated {
		t.Fatalf("create status = %d, want 201 (%s)", code, raw)
	}

	got := decode(t, raw)
	if got.Type != "Microsoft.SignalRService/webPubSub" {
		t.Errorf("type = %q", got.Type)
	}

	if got.Properties.HostName != "wps1.webpubsub.azure.com" {
		t.Errorf("hostName = %q", got.Properties.HostName)
	}

	if got.Properties.PublicPort != 443 || got.Properties.ServerPort != 443 {
		t.Errorf("ports = %d/%d", got.Properties.PublicPort, got.Properties.ServerPort)
	}

	if got.Sku == nil || got.Sku.Tier != "Standard" || got.Sku.Size != "S1" {
		t.Errorf("sku = %+v", got.Sku)
	}

	if got.Identity == nil || got.Identity.PrincipalID == "" || got.Identity.TenantID == "" {
		t.Errorf("identity ids = %+v", got.Identity)
	}

	if got.Kind != "WebPubSub" {
		t.Errorf("kind = %q, want WebPubSub", got.Kind)
	}

	if got.Properties.LiveTrace == nil || got.Properties.LiveTrace.Enabled != "true" ||
		len(got.Properties.LiveTrace.Categories) != 1 {
		t.Errorf("liveTrace = %+v", got.Properties.LiveTrace)
	}
}

func TestWireGetIsByteStable(t *testing.T) {
	srv := newServer(t)
	path := basePath + "wps1" + apiVer

	if code, raw := do(t, srv, http.MethodPut, path, createBody); code != http.StatusCreated {
		t.Fatalf("create: %d (%s)", code, raw)
	}

	_, a := do(t, srv, http.MethodGet, path, "")
	_, b := do(t, srv, http.MethodGet, path, "")

	if !bytes.Equal(a, b) {
		t.Errorf("GET not byte-stable:\n a=%s\n b=%s", a, b)
	}
}

func TestWirePatchMergesAndPreservesComputed(t *testing.T) {
	srv := newServer(t)
	path := basePath + "wps1" + apiVer

	_, raw := do(t, srv, http.MethodPut, path, createBody)
	before := decode(t, raw)

	patch := `{"sku": {"name": "Standard_S1", "capacity": 3}, "tags": {"env": "prod"}}`

	code, praw := do(t, srv, http.MethodPatch, path, patch)
	if code != http.StatusOK {
		t.Fatalf("patch status = %d (%s)", code, praw)
	}

	after := decode(t, praw)
	if after.Sku.Capacity != 3 {
		t.Errorf("capacity = %d, want 3", after.Sku.Capacity)
	}

	if after.Tags["env"] != "prod" {
		t.Errorf("tags = %+v", after.Tags)
	}

	if after.Properties.HostName != before.Properties.HostName ||
		after.Properties.ExternalIP != before.Properties.ExternalIP {
		t.Errorf("computed fields drifted on patch")
	}

	// liveTrace was not mentioned in the PATCH, so it must survive.
	if after.Properties.LiveTrace == nil || after.Properties.LiveTrace.Enabled != "true" {
		t.Errorf("liveTrace not preserved on patch: %+v", after.Properties.LiveTrace)
	}
}

func TestWireListKeysIsStable(t *testing.T) {
	srv := newServer(t)
	path := basePath + "wps1" + apiVer

	if code, raw := do(t, srv, http.MethodPut, path, createBody); code != http.StatusCreated {
		t.Fatalf("create: %d (%s)", code, raw)
	}

	keysPath := basePath + "wps1/listKeys" + apiVer

	code, raw := do(t, srv, http.MethodPost, keysPath, "")
	if code != http.StatusOK {
		t.Fatalf("listKeys status = %d (%s)", code, raw)
	}

	var first keysResp
	if err := json.Unmarshal(raw, &first); err != nil {
		t.Fatalf("unmarshal keys: %v", err)
	}

	if first.PrimaryKey == "" || first.PrimaryConnectionString == "" {
		t.Fatalf("empty keys: %+v", first)
	}

	_, raw2 := do(t, srv, http.MethodPost, keysPath, "")
	if !bytes.Equal(raw, raw2) {
		t.Errorf("listKeys not stable:\n a=%s\n b=%s", raw, raw2)
	}
}

func TestWireDeleteIdempotent(t *testing.T) {
	srv := newServer(t)
	path := basePath + "wps1" + apiVer

	do(t, srv, http.MethodPut, path, createBody)

	if code, _ := do(t, srv, http.MethodDelete, path, ""); code != http.StatusOK {
		t.Errorf("first delete = %d, want 200", code)
	}

	if code, _ := do(t, srv, http.MethodDelete, path, ""); code != http.StatusNoContent {
		t.Errorf("second delete = %d, want 204", code)
	}

	if code, _ := do(t, srv, http.MethodGet, path, ""); code != http.StatusNotFound {
		t.Errorf("get after delete = %d, want 404", code)
	}
}

func TestWireList(t *testing.T) {
	srv := newServer(t)

	for _, n := range []string{"a", "b"} {
		do(t, srv, http.MethodPut, basePath+n+apiVer, createBody)
	}

	code, raw := do(t, srv, http.MethodGet, basePath+apiVer, "")
	if code != http.StatusOK {
		t.Fatalf("list status = %d", code)
	}

	var out struct {
		Value []wireResp `json:"value"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal list: %v", err)
	}

	if len(out.Value) != 2 {
		t.Errorf("list len = %d, want 2", len(out.Value))
	}
}

func TestWireRestart(t *testing.T) {
	srv := newServer(t)
	path := basePath + "wps1" + apiVer
	restartPath := basePath + "wps1/restart" + apiVer

	if code, raw := do(t, srv, http.MethodPost, restartPath, ""); code != http.StatusNotFound {
		t.Errorf("restart missing: %d (%s), want 404", code, raw)
	}

	if code, raw := do(t, srv, http.MethodPut, path, createBody); code != http.StatusCreated {
		t.Fatalf("create: %d (%s)", code, raw)
	}

	_, before := do(t, srv, http.MethodGet, path, "")

	code, raw := do(t, srv, http.MethodPost, restartPath, "")
	if code != http.StatusNoContent {
		t.Errorf("restart: %d (%s), want 204", code, raw)
	}

	if len(raw) != 0 && code == http.StatusNoContent {
		t.Errorf("restart returned a body: %s", raw)
	}

	_, after := do(t, srv, http.MethodGet, path, "")
	if !bytes.Equal(before, after) {
		t.Errorf("restart changed the resource:\n before: %s\n after: %s", before, after)
	}

	if code, raw := do(t, srv, http.MethodGet, restartPath, ""); code == http.StatusNoContent || code == http.StatusOK {
		t.Errorf("GET restart: %d (%s), want an error", code, raw)
	}

	if code, raw := do(t, srv, http.MethodDelete, path, ""); code != http.StatusOK {
		t.Fatalf("delete: %d (%s)", code, raw)
	}

	if code, raw := do(t, srv, http.MethodPost, restartPath, ""); code != http.StatusNotFound {
		t.Errorf("restart deleted resource: %d (%s), want 404", code, raw)
	}
}

func TestWireRegenerateKey(t *testing.T) {
	srv := newServer(t)
	path := basePath + "keywp" + apiVer
	listPath := basePath + "keywp/listKeys" + apiVer
	regenPath := basePath + "keywp/regenerateKey" + apiVer

	if code, raw := do(t, srv, http.MethodPut, path, createBody); code != http.StatusCreated {
		t.Fatalf("create: %d (%s)", code, raw)
	}

	_, raw := do(t, srv, http.MethodPost, listPath, "")
	var initial keysResp
	if err := json.Unmarshal(raw, &initial); err != nil {
		t.Fatalf("unmarshal initial keys: %v", err)
	}

	// Regenerate Primary -> new primaryKey, same secondaryKey, persisted in listKeys.
	code, raw := do(t, srv, http.MethodPost, regenPath, `{"keyType":"Primary"}`)
	if code != http.StatusOK {
		t.Fatalf("regenerate Primary status = %d (%s), want 200", code, raw)
	}

	var afterPrimary keysResp
	if err := json.Unmarshal(raw, &afterPrimary); err != nil {
		t.Fatalf("unmarshal primary keys: %v", err)
	}

	if afterPrimary.PrimaryKey == initial.PrimaryKey || afterPrimary.PrimaryConnectionString == initial.PrimaryConnectionString {
		t.Errorf("Primary key did not rotate: before=%+v after=%+v", initial, afterPrimary)
	}

	if afterPrimary.SecondaryKey != initial.SecondaryKey || afterPrimary.SecondaryConnectionString != initial.SecondaryConnectionString {
		t.Errorf("Secondary key changed when regenerating Primary: before=%+v after=%+v", initial, afterPrimary)
	}

	_, raw = do(t, srv, http.MethodPost, listPath, "")
	var listed keysResp
	if err := json.Unmarshal(raw, &listed); err != nil {
		t.Fatalf("unmarshal listed keys: %v", err)
	}

	if listed != afterPrimary {
		t.Errorf("listKeys = %+v, want %+v", listed, afterPrimary)
	}

	// Regenerate Secondary -> new secondaryKey, same primaryKey.
	code, raw = do(t, srv, http.MethodPost, regenPath, `{"keyType":"Secondary"}`)
	if code != http.StatusOK {
		t.Fatalf("regenerate Secondary status = %d (%s), want 200", code, raw)
	}

	var afterSecondary keysResp
	if err := json.Unmarshal(raw, &afterSecondary); err != nil {
		t.Fatalf("unmarshal secondary keys: %v", err)
	}

	if afterSecondary.PrimaryKey != afterPrimary.PrimaryKey || afterSecondary.SecondaryKey == afterPrimary.SecondaryKey {
		t.Errorf("Secondary rotation mismatch: before=%+v after=%+v", afterPrimary, afterSecondary)
	}

	// Regenerate Salt -> both keys rotate.
	code, raw = do(t, srv, http.MethodPost, regenPath, `{"keyType":"Salt"}`)
	if code != http.StatusOK {
		t.Fatalf("regenerate Salt status = %d (%s), want 200", code, raw)
	}

	var afterSalt keysResp
	if err := json.Unmarshal(raw, &afterSalt); err != nil {
		t.Fatalf("unmarshal salt keys: %v", err)
	}

	if afterSalt.PrimaryKey == afterSecondary.PrimaryKey || afterSalt.SecondaryKey == afterSecondary.SecondaryKey {
		t.Errorf("Salt rotation did not change both keys: before=%+v after=%+v", afterSecondary, afterSalt)
	}

	assertARMError := func(name string, code int, raw []byte, wantStatus int, wantCode string) {
		t.Helper()
		if code != wantStatus {
			t.Errorf("%s: status = %d (%s), want %d", name, code, raw, wantStatus)
			return
		}

		var env struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal(raw, &env); err != nil {
			t.Errorf("%s: decode error body %q: %v", name, raw, err)
			return
		}

		if env.Error.Code != wantCode {
			t.Errorf("%s: error.code = %q (%s), want %q", name, env.Error.Code, raw, wantCode)
		}
	}

	// Invalid keyType returns 400 InvalidParameter.
	code, raw = do(t, srv, http.MethodPost, regenPath, `{"keyType":"Bogus"}`)
	assertARMError("Bogus keyType", code, raw, http.StatusBadRequest, "InvalidParameter")

	// Empty keyType returns 400 InvalidParameter.
	code, raw = do(t, srv, http.MethodPost, regenPath, `{}`)
	assertARMError("empty keyType", code, raw, http.StatusBadRequest, "InvalidParameter")

	// Extra path segments are rejected with 404 InvalidResourceType without rotating keys.
	code, raw = do(t, srv, http.MethodPost, basePath+"keywp/regenerateKey/ignored"+apiVer, `{"keyType":"Primary"}`)
	assertARMError("extra path segment", code, raw, http.StatusNotFound, "InvalidResourceType")

	// Missing resource returns 404 ResourceNotFound for valid, empty, malformed, and invalid-keyType bodies.
	for _, tc := range []struct {
		name string
		body string
	}{
		{"missing valid", `{"keyType":"Primary"}`},
		{"missing empty", ""},
		{"missing malformed", "{"},
		{"missing invalid keyType", `{"keyType":"Bogus"}`},
	} {
		code, raw = do(t, srv, http.MethodPost, basePath+"nope/regenerateKey"+apiVer, tc.body)
		assertARMError(tc.name, code, raw, http.StatusNotFound, "ResourceNotFound")
	}
}

func decodeARMErrorCode(t *testing.T, raw []byte) string {
	t.Helper()

	var out struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}

	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal error: %v (%s)", err, raw)
	}

	return out.Error.Code
}

func TestWirePutDifferentLocationReturnsConflict(t *testing.T) {
	srv := newServer(t)
	path := basePath + "dupwp" + apiVer

	create := `{"location":"eastus","tags":{"env":"dev"},"sku":{"name":"Standard_S1","capacity":1}}`
	if code, raw := do(t, srv, http.MethodPut, path, create); code != http.StatusCreated {
		t.Fatalf("create status = %d, want 201 (%s)", code, raw)
	}

	move := `{"location":"westus","tags":{"env":"moved"},"sku":{"name":"Standard_S1","capacity":2}}`

	code, raw := do(t, srv, http.MethodPut, path, move)
	if code != http.StatusConflict {
		t.Fatalf("PUT with different location status = %d, want 409 (%s)", code, raw)
	}

	if errCode := decodeARMErrorCode(t, raw); errCode != "InvalidResourceLocation" {
		t.Errorf("error code = %q, want InvalidResourceLocation (%s)", errCode, raw)
	}

	// Stored resource must keep the original location and fields.
	getCode, getRaw := do(t, srv, http.MethodGet, path, "")
	if getCode != http.StatusOK {
		t.Fatalf("get status = %d (%s)", getCode, getRaw)
	}

	stored := decode(t, getRaw)
	if stored.Location != "eastus" {
		t.Errorf("stored location = %q, want eastus", stored.Location)
	}

	if stored.Tags["env"] != "dev" || stored.Sku.Capacity != 1 {
		t.Errorf("stored resource mutated after rejected PUT: tags=%v sku=%+v", stored.Tags, stored.Sku)
	}

	// Same location in another casing or display form must still succeed and keep stored value.
	sameCasing := `{"location":"East US","tags":{"env":"prod"},"sku":{"name":"Standard_S1","capacity":2}}`

	code, raw = do(t, srv, http.MethodPut, path, sameCasing)
	if code != http.StatusOK {
		t.Fatalf("PUT with same location different casing status = %d, want 200 (%s)", code, raw)
	}

	updated := decode(t, raw)
	if updated.Location != "eastus" {
		t.Errorf("updated location = %q, want preserved eastus", updated.Location)
	}

	if updated.Tags["env"] != "prod" || updated.Sku.Capacity != 2 {
		t.Errorf("mutable fields not updated: tags=%v sku=%+v", updated.Tags, updated.Sku)
	}
}

func TestWirePatchLocationHandling(t *testing.T) {
	srv := newServer(t)
	path := basePath + "wps1" + apiVer

	if code, raw := do(t, srv, http.MethodPut, path, createBody); code != http.StatusCreated {
		t.Fatalf("create status = %d, want 201 (%s)", code, raw)
	}

	// PATCH without location must succeed and preserve location.
	code, raw := do(t, srv, http.MethodPatch, path, `{"tags":{"step":"no-loc"}}`)
	if code != http.StatusOK {
		t.Fatalf("PATCH without location status = %d, want 200 (%s)", code, raw)
	}

	if got := decode(t, raw); got.Location != "East US" || got.Tags["step"] != "no-loc" {
		t.Errorf("after PATCH without location: location=%q tags=%v", got.Location, got.Tags)
	}

	// PATCH with same location in different casing must succeed and preserve stored location.
	code, raw = do(t, srv, http.MethodPatch, path, `{"location":"eastus","tags":{"step":"same-loc"}}`)
	if code != http.StatusOK {
		t.Fatalf("PATCH with same location status = %d, want 200 (%s)", code, raw)
	}

	if got := decode(t, raw); got.Location != "East US" || got.Tags["step"] != "same-loc" {
		t.Errorf("after PATCH same location: location=%q tags=%v", got.Location, got.Tags)
	}

	// PATCH with different location must return 409 InvalidResourceLocation and leave resource untouched.
	code, raw = do(t, srv, http.MethodPatch, path, `{"location":"westus","tags":{"step":"moved"}}`)
	if code != http.StatusConflict {
		t.Fatalf("PATCH with different location status = %d, want 409 (%s)", code, raw)
	}

	if errCode := decodeARMErrorCode(t, raw); errCode != "InvalidResourceLocation" {
		t.Errorf("PATCH error code = %q, want InvalidResourceLocation (%s)", errCode, raw)
	}

	_, getRaw := do(t, srv, http.MethodGet, path, "")
	if got := decode(t, getRaw); got.Location != "East US" || got.Tags["step"] != "same-loc" {
		t.Errorf("resource mutated on rejected PATCH: location=%q tags=%v", got.Location, got.Tags)
	}
}
