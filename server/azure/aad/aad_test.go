package aad

import (
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	aadprov "github.com/stackshy/cloudemu/v2/providers/azure/aad"
	"github.com/stackshy/cloudemu/v2/server"
)

const testTenant = "11111111-1111-1111-1111-111111111111"

// newTestToken returns a token handler whose issuer runs on clock.
func newTestToken(tenantID string, clock config.Clock) *TokenHandler {
	return NewToken(tenantID, aadprov.NewIssuer(clock))
}

// accessClaims are the claims the token tests read from an issued token.
type accessClaims struct {
	ObjectID string `json:"oid"`
	TenantID string `json:"tid"`
	AppID    string `json:"appid"`
	Expires  int64  `json:"exp"`
}

// tlsState is a non-nil ConnectionState so a test request reports an https
// scheme to baseURL (its presence, not its contents, is what matters).
var tlsState = tls.ConnectionState{}

func TestMetadataMatches(t *testing.T) {
	h := NewMetadata()

	if !servetest.Claims(h, httptest.NewRequest(http.MethodGet, "/metadata/endpoints", nil)) {
		t.Fatal("expected GET /metadata/endpoints to match")
	}

	// go-azure-sdk sometimes emits a doubled leading slash; it must still match.
	if !servetest.Claims(h, httptest.NewRequest(http.MethodGet, "//metadata/endpoints", nil)) {
		t.Fatal("expected GET //metadata/endpoints (doubled slash) to match")
	}

	if servetest.Claims(h, httptest.NewRequest(http.MethodPost, "/metadata/endpoints", nil)) {
		t.Fatal("POST /metadata/endpoints must not match")
	}

	if servetest.Claims(h, httptest.NewRequest(http.MethodGet, "/subscriptions/x", nil)) {
		t.Fatal("an ARM path must not match the metadata handler")
	}
}

func TestMetadataDocumentSelfReferential(t *testing.T) {
	h := NewMetadata()

	req := httptest.NewRequest(http.MethodGet, "/metadata/endpoints", nil)
	req.Host = "127.0.0.1:16000"
	req.TLS = &tlsState

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	if ct := rec.Header().Get("Content-Type"); ct != contentTypeJSON {
		t.Fatalf("content-type = %q", ct)
	}

	var doc metadataDocument
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("decode: %v", err)
	}

	const wantBase = "https://127.0.0.1:16000"

	// The three fields go-azure-sdk's FromEndpoint validates as required.
	if doc.Name == "" {
		t.Error("name must be non-empty")
	}

	// No trailing slash: go-azure-sdk joins it with "/subscriptions/...", and
	// a doubled slash makes its delete poller drop the resource name.
	if doc.ResourceManager != wantBase {
		t.Errorf("resourceManager = %q, want %q", doc.ResourceManager, wantBase)
	}

	if doc.MicrosoftGraphResourceID == "" {
		t.Error("microsoftGraphResourceId must be non-empty")
	}

	if doc.Authentication.LoginEndpoint != wantBase {
		t.Errorf("loginEndpoint = %q, want %q", doc.Authentication.LoginEndpoint, wantBase)
	}

	// Must be "common" so go-azure-sdk does not classify the environment as Azure
	// Stack (which azurerm then refuses to configure).
	if doc.Authentication.Tenant != "common" {
		t.Errorf("tenant = %q, want %q", doc.Authentication.Tenant, "common")
	}

	if doc.Authentication.IdentityProvider != "AAD" {
		t.Errorf("identityProvider = %q, want AAD", doc.Authentication.IdentityProvider)
	}

	if len(doc.Authentication.Audiences) == 0 {
		t.Error("audiences must be non-empty")
	}
}

func TestMetadataBaseURLSchemeFromTLS(t *testing.T) {
	h := NewMetadata()

	// No TLS on the request → http scheme.
	req := httptest.NewRequest(http.MethodGet, "/metadata/endpoints", nil)
	req.Host = "example:1234"

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	var doc metadataDocument
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if doc.ResourceManager != "http://example:1234" {
		t.Errorf("resourceManager = %q, want http scheme", doc.ResourceManager)
	}
}

func TestTokenMatches(t *testing.T) {
	h := newTestToken(testTenant, config.NewFakeClock(time.Now()))

	cases := []struct {
		method, path string
		want         bool
	}{
		{http.MethodPost, "/" + testTenant + "/oauth2/v2.0/token", true},
		{http.MethodPost, "/" + testTenant + "/oauth2/token", true},
		{http.MethodGet, "/" + testTenant + "/oauth2/v2.0/token", false},
		{http.MethodPost, "/subscriptions/x/resourceGroups/y", false},
		{http.MethodPost, "/" + testTenant + "/oauth2/v2.0/authorize", false},
	}

	for _, c := range cases {
		got := servetest.Claims(h, httptest.NewRequest(c.method, c.path, nil))
		if got != c.want {
			t.Errorf("claims(%s %s) = %v, want %v", c.method, c.path, got, c.want)
		}
	}
}

func TestTokenResponseShapeAndClaims(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	h := newTestToken(testTenant, config.NewFakeClock(now))

	form := url.Values{
		"grant_type":    {"client_credentials"},
		"client_id":     {"33333333-3333-3333-3333-333333333333"},
		"client_secret": {"anything"},
		"scope":         {"https://management.azure.com/.default"},
	}
	req := httptest.NewRequest(http.MethodPost, "/"+testTenant+"/oauth2/v2.0/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Host = "127.0.0.1:16000"
	req.TLS = &tlsState

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	var resp tokenResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if resp.TokenType != "Bearer" {
		t.Errorf("token_type = %q, want Bearer", resp.TokenType)
	}

	if resp.ExpiresIn != 3600 || resp.ExtExpiresIn != 3600 {
		t.Errorf("expires_in/ext = %d/%d, want 3600/3600", resp.ExpiresIn, resp.ExtExpiresIn)
	}

	// The access token must be a decodable 3-part JWT carrying oid/tid/appid so a
	// client resolves the principal without a Graph lookup.
	parts := strings.Split(resp.AccessToken, ".")
	if len(parts) != 3 {
		t.Fatalf("access_token has %d parts, want 3", len(parts))
	}

	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("decode payload: %v", err)
	}

	var c accessClaims
	if err := json.Unmarshal(payload, &c); err != nil {
		t.Fatalf("decode claims: %v", err)
	}

	if c.ObjectID != "22222222-2222-2222-2222-222222222222" {
		t.Errorf("oid = %q, want the bootstrap service principal", c.ObjectID)
	}

	if c.TenantID != testTenant {
		t.Errorf("tid = %q, want %q", c.TenantID, testTenant)
	}

	if c.AppID != "33333333-3333-3333-3333-333333333333" {
		t.Errorf("appid = %q, want the request client_id", c.AppID)
	}

	if c.Expires != now.Add(time.Hour).Unix() {
		t.Errorf("exp = %d, want %d", c.Expires, now.Add(time.Hour).Unix())
	}
}

func TestTokenRejectsUnsupportedGrantType(t *testing.T) {
	h := newTestToken(testTenant, config.NewFakeClock(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)))

	post := func(form url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/"+testTenant+"/oauth2/v2.0/token", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Host = "127.0.0.1:16000"
		req.TLS = &tlsState
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	rec := post(url.Values{"grant_type": {"bogus"}, "client_id": {"x"}})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bogus grant_type status = %d, want 400 (body: %s)", rec.Code, rec.Body.String())
	}
	var errResp struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil {
		t.Fatalf("decode error response: %v", err)
	}
	if errResp.Error != "unsupported_grant_type" {
		t.Fatalf("error = %q, want unsupported_grant_type", errResp.Error)
	}

	for _, gt := range []string{
		"",
		"client_credentials",
		"authorization_code",
		"refresh_token",
		"password",
		"urn:ietf:params:oauth:grant-type:jwt-bearer",
		"urn:ietf:params:oauth:grant-type:device_code",
	} {
		form := url.Values{"client_id": {"x"}}
		if gt != "" {
			form.Set("grant_type", gt)
		}
		if got := post(form).Code; got != http.StatusOK {
			t.Errorf("grant_type=%q status = %d, want 200", gt, got)
		}
	}
}

func TestTokenDefaultAppIDWhenNoClientID(t *testing.T) {
	h := newTestToken(testTenant, config.NewFakeClock(time.Now()))

	req := httptest.NewRequest(http.MethodPost, "/"+testTenant+"/oauth2/v2.0/token", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	var resp tokenResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}

	parts := strings.Split(resp.AccessToken, ".")
	payload, _ := base64.RawURLEncoding.DecodeString(parts[1])

	var c accessClaims
	if err := json.Unmarshal(payload, &c); err != nil {
		t.Fatalf("decode claims: %v", err)
	}

	if c.AppID != "00000000-0000-0000-0000-000000000001" {
		t.Errorf("appid = %q, want the default app", c.AppID)
	}
}

func TestTenantForRequest(t *testing.T) {
	h := newTestToken("fallback-tenant", config.NewFakeClock(time.Now()))

	cases := map[string]string{
		"/" + testTenant + "/oauth2/v2.0/token": testTenant,
		"/" + testTenant + "/oauth2/token":      testTenant,
		"/oauth2/v2.0/token":                    "fallback-tenant",
	}

	for path, want := range cases {
		req := httptest.NewRequest(http.MethodPost, path, nil)
		if got := h.tenantForRequest(req); got != want {
			t.Errorf("tenantForRequest(%q) = %q, want %q", path, got, want)
		}
	}
}

// TestIsBootstrapRequest: a request is exempt from the auth gate only when
// an AAD handler will serve it (same method and path as its routes). Any other
// method on these paths can reach the blob fallback, so it must not be exempt.
func TestIsBootstrapRequest(t *testing.T) {
	cases := []struct {
		method, path string
		want         bool
	}{
		{http.MethodGet, "/metadata/endpoints", true},
		{http.MethodGet, "//metadata/endpoints", true},
		{http.MethodPost, "/" + testTenant + "/oauth2/v2.0/token", true},
		{http.MethodPost, "/tenant/oauth2/token", true},
		{http.MethodGet, "/" + testTenant + "/v2.0/.well-known/openid-configuration", true},
		{http.MethodGet, "/common/.well-known/openid-configuration", true},
		{http.MethodGet, "/" + testTenant + "/discovery/v2.0/keys", true},
		{http.MethodGet, "/common/discovery/keys", true},

		// Wrong method for the handler: these would fall through to blob storage.
		{http.MethodPut, "/mycontainer/.well-known/openid-configuration", false},
		{http.MethodDelete, "/mycontainer/v2.0/.well-known/openid-configuration", false},
		{http.MethodPut, "/common/discovery/keys", false},
		{http.MethodGet, "/mycontainer/oauth2/token", false},
		{http.MethodPut, "/mycontainer/oauth2/v2.0/token", false},
		{http.MethodPost, "/metadata/endpoints", false},

		{http.MethodGet, "/subscriptions/x", false},
		{http.MethodGet, "/metadata/other", false},
		{http.MethodGet, "/foo", false},
		{http.MethodGet, "/myaccount/discovery/keys", false},

		// Unsupported interactive flows answer an error, so they are exempt too.
		{http.MethodPost, "/organizations/oauth2/v2.0/devicecode", true},
		{http.MethodGet, "/" + testTenant + "/oauth2/v2.0/authorize", true},
		{http.MethodPost, "/mycontainer/oauth2/v2.0/devicecode", false},
	}

	hs := []server.Handler{&MetadataHandler{}, &TokenHandler{}, &OpenIDHandler{}, &UnsupportedFlowHandler{}}

	for _, c := range cases {
		got := slices.ContainsFunc(hs, func(h server.Handler) bool {
			return servetest.Public(h, httptest.NewRequest(c.method, c.path, nil))
		})
		if got != c.want {
			t.Errorf("%s %s public = %v, want %v", c.method, c.path, got, c.want)
		}
	}
}

// oidcGet serves one GET through the OpenID handler, on an https request whose
// Host is the emulator's own address, and returns the recorder.
func oidcGet(t *testing.T, h *OpenIDHandler, path string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Host = "127.0.0.1:16000"
	req.TLS = &tlsState

	if !servetest.Claims(h, req) {
		t.Fatalf("GET %s does not match the OpenID handler", path)
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d, want 200", path, rec.Code)
	}

	return rec
}

func TestOpenIDMatches(t *testing.T) {
	h := NewOpenID()

	yes := []string{
		"/" + testTenant + "/v2.0/.well-known/openid-configuration",
		"/" + testTenant + "/.well-known/openid-configuration",
		"/contoso.onmicrosoft.com/v2.0/.well-known/openid-configuration",
		"/organizations/v2.0/.well-known/openid-configuration",
		"/" + testTenant + "/discovery/v2.0/keys",
		"/" + testTenant + "/discovery/keys",
		"/common/discovery/v2.0/keys",
		"/common/discovery/keys",
		// A domain tenant's jwks_uri: storage account names have no dot.
		"/contoso.onmicrosoft.com/discovery/v2.0/keys",
		"/contoso.onmicrosoft.com/discovery/keys",
	}
	for _, p := range yes {
		if !servetest.Claims(h, httptest.NewRequest(http.MethodGet, p, nil)) {
			t.Errorf("GET %s should match", p)
		}
	}

	no := []struct{ method, path string }{
		{http.MethodPost, "/" + testTenant + "/v2.0/.well-known/openid-configuration"},
		{http.MethodGet, "/.well-known/openid-configuration"},
		{http.MethodGet, "/a/b/v2.0/.well-known/openid-configuration"},
		// A path-style blob GET (account/container/blob) must stay with blob storage.
		{http.MethodGet, "/myaccount/discovery/keys"},
		{http.MethodGet, "/myaccount/discovery/v2.0/keys"},
		{http.MethodGet, "/subscriptions/x"},
	}
	for _, c := range no {
		if servetest.Claims(h, httptest.NewRequest(c.method, c.path, nil)) {
			t.Errorf("%s %s must not match", c.method, c.path)
		}
	}

	// On a storage account host these paths name a blob, never a document.
	for _, p := range []string{
		"/.well-known/openid-configuration", "/v2.0/.well-known/openid-configuration",
		"/ctr1/.well-known/openid-configuration", "/common/discovery/keys",
	} {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		req.Host = "acct1.blob.core.windows.net"

		if servetest.Claims(h, req) {
			t.Errorf("GET %s on a storage host must not match", p)
		}
	}
}

func TestUnsupportedFlow(t *testing.T) {
	h := NewUnsupportedFlow()

	for _, c := range []struct {
		method, path, host string
		want               bool
	}{
		{http.MethodPost, "/organizations/oauth2/v2.0/devicecode", "", true},
		{http.MethodPost, "/" + testTenant + "/oauth2/devicecode", "", true},
		{http.MethodGet, "/contoso.onmicrosoft.com/oauth2/v2.0/authorize", "", true},
		{http.MethodGet, "/common/oauth2/v2.0/logout", "", true},
		{http.MethodPut, "/mycontainer/oauth2/v2.0/devicecode", "", false},
		{http.MethodPost, "/organizations/oauth2/v2.0/devicecode", "acct1.blob.core.windows.net", false},
		{http.MethodPost, "/organizations/oauth2/v2.0/token", "", false},
	} {
		req := httptest.NewRequest(c.method, c.path, nil)
		if c.host != "" {
			req.Host = c.host
		}

		if got := servetest.Claims(h, req); got != c.want {
			t.Errorf("claims(%s %s host %q) = %v, want %v", c.method, c.path, c.host, got, c.want)
		}
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/organizations/oauth2/v2.0/devicecode", nil))

	var body struct {
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v (%s)", err, rec.Body.String())
	}

	if rec.Code != http.StatusBadRequest || body.Error != "invalid_request" || body.Description == "" {
		t.Fatalf("response = %d %+v, want 400 invalid_request with a description", rec.Code, body)
	}

	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("Content-Type = %q, want JSON", ct)
	}
}

func TestRequestedAudience(t *testing.T) {
	for _, c := range []struct{ scope, resource, want string }{
		{"https://storage.azure.com/.default", "", "https://storage.azure.com"},
		{"openid offline_access https://vault.azure.net/.default", "", "https://vault.azure.net"},
		{"https://management.core.windows.net//.default", "", "https://management.core.windows.net/"},
		{"https://127.0.0.1:4568/.default", "", "https://127.0.0.1:4568"},
		{"https://graph.microsoft.com/User.Read", "", "https://graph.microsoft.com"},
		{"api://11111111-2222-3333-4444-555555555555/.default", "", "api://11111111-2222-3333-4444-555555555555"},
		{"2ff814a6-3304-4ab8-85cb-cd0e6f879c1d/.default", "", "2ff814a6-3304-4ab8-85cb-cd0e6f879c1d"},
		{"", "2ff814a6-3304-4ab8-85cb-cd0e6f879c1d", "2ff814a6-3304-4ab8-85cb-cd0e6f879c1d"},
		{"", "https://management.azure.com/", "https://management.azure.com/"},
		{"https://storage.azure.com/.default", "https://vault.azure.net", "https://vault.azure.net"},
		{"https://storage.azure.com", "", "https://storage.azure.com"},
		{"openid profile", "", ""},
		{"", "", ""},
	} {
		if got := requestedAudience(c.scope, c.resource); got != c.want {
			t.Errorf("requestedAudience(%q, %q) = %q, want %q", c.scope, c.resource, got, c.want)
		}
	}
}

// TestOpenIDConfigurationV2 checks the fields MSAL (az login) reads: the token
// and authorize endpoints point back at the emulator, keep the port and the
// tenant, and the token endpoint is one the TokenHandler serves.
func TestOpenIDConfigurationV2(t *testing.T) {
	h := NewOpenID()
	rec := oidcGet(t, h, "/"+testTenant+"/v2.0/.well-known/openid-configuration")

	if ct := rec.Header().Get("Content-Type"); ct != contentTypeJSON {
		t.Fatalf("content-type = %q", ct)
	}

	var doc map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("decode: %v", err)
	}

	base := "https://127.0.0.1:16000/" + testTenant
	want := map[string]string{
		"issuer":                        base + "/v2.0",
		"authorization_endpoint":        base + "/oauth2/v2.0/authorize",
		"token_endpoint":                base + "/oauth2/v2.0/token",
		"device_authorization_endpoint": base + "/oauth2/v2.0/devicecode",
		"jwks_uri":                      base + "/discovery/v2.0/keys",
	}
	for k, v := range want {
		if doc[k] != v {
			t.Errorf("%s = %v, want %s", k, doc[k], v)
		}
	}

	tok, _ := doc["token_endpoint"].(string)
	u, _ := url.Parse(tok)
	if !servetest.Claims(newTestToken(testTenant, config.NewFakeClock(time.Now())), httptest.NewRequest(http.MethodPost, u.Path, nil)) {
		t.Fatalf("token_endpoint %s is not served by the TokenHandler", tok)
	}

	if !servetest.Claims(h, httptest.NewRequest(http.MethodGet, strings.TrimPrefix(want["jwks_uri"], "https://127.0.0.1:16000"), nil)) {
		t.Fatalf("jwks_uri %s is not served by the OpenID handler", want["jwks_uri"])
	}
}

// TestOpenIDConfigurationV1 checks the v1 document uses the v1 endpoints and the
// sts.windows.net issuer, the same issuer the token handler puts in tokens.
func TestOpenIDConfigurationV1(t *testing.T) {
	rec := oidcGet(t, NewOpenID(), "/"+testTenant+"/.well-known/openid-configuration")

	var doc map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("decode: %v", err)
	}

	base := "https://127.0.0.1:16000/" + testTenant
	want := map[string]string{
		"issuer":                 "https://sts.windows.net/" + testTenant + "/",
		"authorization_endpoint": base + "/oauth2/authorize",
		"token_endpoint":         base + "/oauth2/token",
		"jwks_uri":               base + "/discovery/keys",
	}
	for k, v := range want {
		if doc[k] != v {
			t.Errorf("%s = %v, want %s", k, doc[k], v)
		}
	}
}

// TestOpenIDConfigurationMultiTenantIssuer checks that, as on Entra, the common
// endpoints publish the {tenantid} placeholder issuer.
func TestOpenIDConfigurationMultiTenantIssuer(t *testing.T) {
	rec := oidcGet(t, NewOpenID(), "/common/v2.0/.well-known/openid-configuration")

	var doc map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if want := "https://127.0.0.1:16000/{tenantid}/v2.0"; doc["issuer"] != want {
		t.Fatalf("issuer = %v, want %s", doc["issuer"], want)
	}

	if want := "https://127.0.0.1:16000/common/oauth2/v2.0/token"; doc["token_endpoint"] != want {
		t.Fatalf("token_endpoint = %v, want %s", doc["token_endpoint"], want)
	}
}

// TestOpenIDKeysEmpty checks the JWKS endpoint returns a valid, empty key set:
// CloudEmu tokens carry a placeholder signature, so there is no key to publish.
func TestOpenIDKeysEmpty(t *testing.T) {
	rec := oidcGet(t, NewOpenID(), "/"+testTenant+"/discovery/v2.0/keys")

	if got := strings.TrimSpace(rec.Body.String()); got != `{"keys":[]}` {
		t.Fatalf("keys body = %s, want {\"keys\":[]}", got)
	}
}
