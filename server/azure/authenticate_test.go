package azure

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureprovider "github.com/stackshy/cloudemu/v2/providers/azure"
	aadprov "github.com/stackshy/cloudemu/v2/providers/azure/aad"
	azuredatabricks "github.com/stackshy/cloudemu/v2/providers/azure/databricks"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/authctx"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// jwtWith builds an unsigned three-part JWT carrying the given claims, the shape
// the gate parses (it validates claims, not the signature).
func jwtWith(t *testing.T, claims map[string]any) string {
	t.Helper()

	enc := base64.RawURLEncoding.EncodeToString

	header, err := json.Marshal(map[string]any{"alg": "RS256", "typ": "JWT"})
	if err != nil {
		t.Fatalf("marshal header: %v", err)
	}

	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("marshal claims: %v", err)
	}

	return enc(header) + "." + enc(payload) + "." + enc([]byte("sig"))
}

// realTokens is the token issuer a hand-built EnforceAuth server gets: the
// provider's issuer on the default clock.
func realTokens() *aadprov.Issuer { return aadprov.NewIssuer(config.NewOptions().Clock) }

// TestEnforceAuthNeedsTokens: under EnforceAuth a server without Tokens cannot
// verify a bearer token, so New refuses to build it.
func TestEnforceAuthNeedsTokens(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("New(Drivers{EnforceAuth: true}) without Tokens did not panic")
		}
	}()

	New(Drivers{EnforceAuth: true})
}

// invalidTokenCode is ARM's code for a missing or refused bearer token.
const invalidTokenCode = "InvalidAuthenticationToken"

// runGate feeds a request carrying authHeader through the authenticate stage under
// fixedNow and returns whether it passed plus the recorded response.
func runGate(t *testing.T, authHeader string, fixedNow time.Time) (bool, *authctx.AzurePrincipal, *httptest.ResponseRecorder) {
	t.Helper()

	gate := newBearerAuthenticator(aadprov.NewIssuer(config.NewFakeClock(fixedNow)))

	req := httptest.NewRequest(http.MethodGet, "/subscriptions/sub/resource", nil)
	if authHeader != "" {
		req.Header.Set("Authorization", authHeader)
	}

	rec := httptest.NewRecorder()

	ctx, err := gate.Authenticate(req, &server.Call{})
	if err != nil {
		azurearm.ARM.WriteError(rec, req, err)
		return false, nil, rec
	}

	var principal *authctx.AzurePrincipal
	if p, ok := authctx.AzurePrincipalFrom(ctx); ok {
		principal = &p
	}

	return true, principal, rec
}

func assertGate401(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}

	if rec.Header().Get("WWW-Authenticate") == "" {
		t.Error("missing WWW-Authenticate header")
	}

	var envelope struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode error body %q: %v", rec.Body.String(), err)
	}

	if envelope.Error.Code != invalidTokenCode {
		t.Fatalf("error code = %q, want %q", envelope.Error.Code, invalidTokenCode)
	}
}

func TestAuthGateRejections(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	tests := []struct {
		name       string
		authHeader string
		claims     map[string]any // when set, wrapped as "Bearer <jwt>"
	}{
		{name: "MissingHeader"},
		{name: "NotBearer", authHeader: "Basic abc"},
		{name: "EmptyBearer", authHeader: "Bearer "},
		{name: "Malformed", authHeader: "Bearer aaa.bbb"},
		{name: "WrongAudience", claims: map[string]any{"aud": "https://evil.example.com", "oid": "o1"}},
		{name: "EmptyAudience", claims: map[string]any{"aud": "", "oid": "o1"}},
		{name: "NoPrincipal", claims: map[string]any{"aud": "https://management.azure.com"}},
		{
			name:   "Expired",
			claims: map[string]any{"aud": "https://management.azure.com", "oid": "o1", "exp": float64(now.Add(-time.Minute).Unix())},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			header := tc.authHeader
			if tc.claims != nil {
				header = "Bearer " + jwtWith(t, tc.claims)
			}

			proceed, _, rec := runGate(t, header, now)
			if proceed {
				t.Fatal("gate proceeded, want rejection")
			}

			assertGate401(t, rec)
		})
	}
}

func TestAuthGateResolvesPrincipal(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	tests := []struct {
		name       string
		claims     map[string]any
		wantObject string
		wantApp    string
		wantTenant string
	}{
		{
			name:       "PrefersOid",
			claims:     map[string]any{"aud": "https://management.azure.com", "oid": "obj-1", "appid": "app-1", "tid": "tenant-1"},
			wantObject: "obj-1", wantApp: "app-1", wantTenant: "tenant-1",
		},
		{
			name:    "AppIDWhenNoOid",
			claims:  map[string]any{"aud": "https://vault.azure.net", "appid": "app-2"},
			wantApp: "app-2",
		},
		{
			name:    "AzpWhenNoAppid",
			claims:  map[string]any{"aud": "https://storage.azure.com", "azp": "app-3"},
			wantApp: "app-3",
		},
		{
			name:       "SubWhenNoOidOrApp",
			claims:     map[string]any{"aud": "https://management.core.windows.net/", "sub": "subj-1"},
			wantObject: "subj-1",
		},
		{
			name:       "AudienceArrayAccepted",
			claims:     map[string]any{"aud": []string{"https://evil.example.com", "https://management.azure.com"}, "oid": "obj-4"},
			wantObject: "obj-4",
		},
		{
			name:       "AbsentExpAccepted",
			claims:     map[string]any{"aud": "https://management.azure.com", "oid": "obj-5"},
			wantObject: "obj-5",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			proceed, principal, _ := runGate(t, "Bearer "+jwtWith(t, tc.claims), now)
			if !proceed {
				t.Fatal("gate rejected a valid token, want proceed")
			}

			if principal == nil {
				t.Fatal("no principal attached to context")
			}

			if principal.ObjectID != tc.wantObject || principal.AppID != tc.wantApp || principal.TenantID != tc.wantTenant {
				t.Fatalf("principal = %+v, want object=%q app=%q tenant=%q",
					*principal, tc.wantObject, tc.wantApp, tc.wantTenant)
			}
		})
	}
}

// TestAuthGateDefaultOff confirms a server built without EnforceAuth installs no
// gate: an unauthenticated request is not rejected at the pre-dispatch stage
// (it reaches handler matching, here yielding the dispatcher's 501 rather than a
// 401 auth error).
func TestAuthGateDefaultOff(t *testing.T) {
	srv := New(Drivers{})

	req := httptest.NewRequest(http.MethodGet, "/subscriptions/sub/resource?api-version=2022-12-01", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code == http.StatusUnauthorized {
		t.Fatal("default-off server rejected an unauthenticated request with 401")
	}
}

// TestAuthGateEnabledRejectsUnauthenticated confirms a server built with
// EnforceAuth installs the gate: an unauthenticated request is rejected with a
// 401 before any handler runs.
func TestAuthGateEnabledRejectsUnauthenticated(t *testing.T) {
	srv := New(Drivers{EnforceAuth: true, Tokens: realTokens()})

	req := httptest.NewRequest(http.MethodGet, "/subscriptions/sub/resource?api-version=2022-12-01", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 under EnforceAuth", rec.Code)
	}

	body, _ := io.ReadAll(rec.Body)

	var envelope struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatalf("decode error body %q: %v", string(body), err)
	}

	if envelope.Error.Code != invalidTokenCode {
		t.Fatalf("error code = %q, want %q", envelope.Error.Code, invalidTokenCode)
	}
}

// emulatorToken gets a token from the server's own OAuth2 token endpoint, the
// way az login and the azurerm provider do, on a request to host.
func emulatorToken(t *testing.T, srv http.Handler, host string, scope ...string) string {
	t.Helper()

	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {"app-1"}, "client_secret": {"x"}}
	if len(scope) > 0 {
		form.Set("scope", strings.Join(scope, " "))
	}
	req := httptest.NewRequest(http.MethodPost, "/11111111-1111-1111-1111-111111111111/oauth2/v2.0/token",
		strings.NewReader(form.Encode()))
	req.Host = host
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("token endpoint status = %d, body %s", rec.Code, rec.Body.String())
	}

	var tok struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &tok); err != nil || tok.AccessToken == "" {
		t.Fatalf("decode token response %q: %v", rec.Body.String(), err)
	}

	return tok.AccessToken
}

// armStatus sends GET /subscriptions with the bearer token to host.
func armStatus(srv http.Handler, host, token string) int {
	req := httptest.NewRequest(http.MethodGet, "/subscriptions?api-version=2022-12-01", nil)
	req.Host = host
	req.Header.Set("Authorization", "Bearer "+token)

	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	return rec.Code
}

// TestAuthGateAcceptsEmulatorIssuedToken: under EnforceAuth, a token from the
// emulator's own token endpoint (audience = the emulator's address) must be
// accepted on that address. Before this, the gate accepted only real Azure
// audiences, so az login and azurerm got a token and then a 401 on every call.
func TestAuthGateAcceptsEmulatorIssuedToken(t *testing.T) {
	srv := New(Drivers{EnforceAuth: true, Tokens: realTokens(), Subscriptions: azureprovider.New().Subscriptions})
	host := "127.0.0.1:16000"

	token := emulatorToken(t, srv, host)

	if code := armStatus(srv, host, token); code != http.StatusOK {
		t.Fatalf("ARM with the emulator's own token: status = %d, want 200", code)
	}

	// The same token sent to a different address keeps failing: the audience is
	// matched against the host the request arrived on, not accepted blindly.
	if code := armStatus(srv, "127.0.0.1:16001", token); code != http.StatusUnauthorized {
		t.Fatalf("emulator token on another host: status = %d, want 401", code)
	}
}

// TestAuthGateOpenIDDiscoveryUnauthenticated: OIDC discovery and the sign-in
// settings of a Kusto cluster precede login, so they must stay reachable
// without a token under EnforceAuth.
func TestAuthGateOpenIDDiscoveryUnauthenticated(t *testing.T) {
	srv := New(Drivers{EnforceAuth: true, Tokens: realTokens(), Kusto: azureprovider.New().Kusto})

	for _, p := range []string{
		"/11111111-1111-1111-1111-111111111111/v2.0/.well-known/openid-configuration",
		"/common/discovery/v2.0/keys",
		"/v1/rest/auth/metadata",
	} {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Errorf("GET %s under EnforceAuth: status = %d, want 200", p, rec.Code)
		}
	}
}

// TestAuthGateBootstrapExemptionIsMethodScoped: under EnforceAuth, a request on a
// bootstrap path with a method no AAD handler serves must go through the gate.
// Otherwise it reaches the blob fallback (/{container}/{blob}) with no token.
func TestAuthGateBootstrapExemptionIsMethodScoped(t *testing.T) {
	srv := New(Drivers{EnforceAuth: true, Tokens: realTokens()})

	for _, c := range []struct{ method, path string }{
		{http.MethodPut, "/mycontainer/.well-known/openid-configuration"},
		{http.MethodPut, "/mycontainer/v2.0/.well-known/openid-configuration"},
		{http.MethodGet, "/mycontainer/oauth2/token"},
		{http.MethodPut, "/mycontainer/oauth2/v2.0/token"},
		{http.MethodPut, "/metadata/endpoints"},
		{http.MethodPost, "/v1/rest/auth/metadata"},
	} {
		req := httptest.NewRequest(c.method, c.path, strings.NewReader("data"))
		req.Header.Set("x-ms-blob-type", "BlockBlob")

		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without a token under EnforceAuth: status = %d, want 401", c.method, c.path, rec.Code)
		}
	}
}

// TestAuthGateAcceptsScopedEmulatorTokens: the token endpoint takes aud from the
// requested scope, as Entra does, so a storage-scoped token works on a storage
// account host and an ARM-scoped token (the emulator's own address) on ARM.
func TestAuthGateAcceptsScopedEmulatorTokens(t *testing.T) {
	srv := New(Drivers{EnforceAuth: true, Tokens: realTokens(), Subscriptions: azureprovider.New().Subscriptions})
	host := "127.0.0.1:16000"

	storageToken := emulatorToken(t, srv, host, "https://storage.azure.com/.default")

	req := httptest.NewRequest(http.MethodGet, "/ctr1?restype=container", nil)
	req.Host = "acct1.blob.core.windows.net"
	req.Header.Set("Authorization", "Bearer "+storageToken)

	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code == http.StatusUnauthorized {
		t.Fatalf("storage-scoped token on a storage host: status 401, body %s", rec.Body.String())
	}

	armToken := emulatorToken(t, srv, host, "https://"+host+"//.default")
	if code := armStatus(srv, host, armToken); code != http.StatusOK {
		t.Fatalf("ARM-scoped emulator token on ARM: status = %d, want 200", code)
	}
}

// TestAuthGateUnsupportedFlowUnauthenticated: under EnforceAuth, the device code
// endpoint answers its JSON error, not a 401, so `az login --use-device-code`
// says why it failed.
func TestAuthGateUnsupportedFlowUnauthenticated(t *testing.T) {
	srv := New(Drivers{EnforceAuth: true, Tokens: realTokens()})

	req := httptest.NewRequest(http.MethodPost, "/organizations/oauth2/v2.0/devicecode", strings.NewReader("client_id=x"))
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"error":"invalid_request"`) {
		t.Fatalf("devicecode under EnforceAuth: status = %d, body %s; want 400 invalid_request", rec.Code, rec.Body.String())
	}
}

// emulatorTokenForResource gets a v1 token (resource=...) from the server's
// own OAuth2 token endpoint, matching `az account get-access-token --resource`.
func emulatorTokenForResource(t *testing.T, srv http.Handler, host, resource string) string {
	t.Helper()

	form := url.Values{
		"grant_type":    {"client_credentials"},
		"client_id":     {"app-1"},
		"client_secret": {"x"},
		"resource":      {resource},
	}
	req := httptest.NewRequest(http.MethodPost, "/11111111-1111-1111-1111-111111111111/oauth2/token",
		strings.NewReader(form.Encode()))
	req.Host = host
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("token endpoint status = %d, body %s", rec.Code, rec.Body.String())
	}

	var tok struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &tok); err != nil || tok.AccessToken == "" {
		t.Fatalf("decode token response %q: %v", rec.Body.String(), err)
	}

	return tok.AccessToken
}

// TestAuthGateAcceptsDatabricksResourceToken: under EnforceAuth, tokens issued
// for the Azure Databricks first-party app ID (via v1 resource=... or v2
// scope=.../.default) must reach GET /api/2.0/clusters/list with 200, while a
// random GUID audience still returns 401.
func TestAuthGateAcceptsDatabricksResourceToken(t *testing.T) {
	srv := New(Drivers{
		DatabricksDataPlane: azuredatabricks.New(config.NewOptions()),
		EnforceAuth:         true,
		Tokens:              realTokens(),
	})
	host := "127.0.0.1:16000"

	for _, tc := range []struct {
		name  string
		token string
		want  int
	}{
		{
			name:  "v1 resource=databricks GUID",
			token: emulatorTokenForResource(t, srv, host, "2ff814a6-3304-4ab8-85cb-cd0e6f879c1d"),
			want:  http.StatusOK,
		},
		{
			name:  "v2 scope=databricks GUID/.default",
			token: emulatorToken(t, srv, host, "2ff814a6-3304-4ab8-85cb-cd0e6f879c1d/.default"),
			want:  http.StatusOK,
		},
		{
			name:  "random GUID resource rejected",
			token: emulatorTokenForResource(t, srv, host, "11111111-2222-3333-4444-555555555555"),
			want:  http.StatusUnauthorized,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/2.0/clusters/list", nil)
			req.Host = host
			req.Header.Set("Authorization", "Bearer "+tc.token)

			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, req)

			if rec.Code != tc.want {
				t.Fatalf("GET /api/2.0/clusters/list (%s): status = %d, want %d; body: %s",
					tc.name, rec.Code, tc.want, rec.Body.String())
			}
		})
	}
}

// clientCredentialsToken asks the emulator's token endpoint for an ARM token the
// way azidentity's ClientSecretCredential does: a client-credentials POST to
// /{tenant}/oauth2/v2.0/token with the ARM .default scope.
func clientCredentialsToken(ctx context.Context, t *testing.T, ts *httptest.Server, tenant string) string {
	t.Helper()

	form := url.Values{
		"grant_type":    {"client_credentials"},
		"client_id":     {"app-1"},
		"client_secret": {"x"},
		"scope":         {"https://management.azure.com/.default"},
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/"+tenant+"/oauth2/v2.0/token",
		strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}

	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("token request: %v", err)
	}
	defer resp.Body.Close()

	var tok struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tok); err != nil || tok.AccessToken == "" {
		t.Fatalf("token response (status %d): %v", resp.StatusCode, err)
	}

	return tok.AccessToken
}

// listResourceGroups lists the subscription's resource groups through the real
// armresources client and returns the status of the first page.
func listResourceGroups(ctx context.Context, ts *httptest.Server, sub, token string) (int, error) {
	c, err := armresources.NewResourceGroupsClient(sub, sdkconfig.AzureTokenCredential(token),
		sdkconfig.AzureClientOptions(ts.URL, ts.Client()))
	if err != nil {
		return 0, err
	}

	_, err = c.NewListPager(nil).NextPage(ctx)

	var re *azcore.ResponseError
	if errors.As(err, &re) {
		return re.StatusCode, nil
	}

	if err != nil {
		return 0, err
	}

	return http.StatusOK, nil
}

// TestAuthGateFollowsProviderClock: a token issued by the emulator expires on
// the provider's clock, so once a FakeClock passes the token's hour the gate
// answers 401.
func TestAuthGateFollowsProviderClock(t *testing.T) {
	ctx := context.Background()
	fc := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	p := azureprovider.New(config.WithAzureSubscriptions("sub"), config.WithClock(fc), config.WithEnforceAuth())

	ts := httptest.NewTLSServer(NewFromProvider(p))
	t.Cleanup(ts.Close)

	token := clientCredentialsToken(ctx, t, ts, defaultTenantID)

	if code, err := listResourceGroups(ctx, ts, p.SubscriptionID, token); err != nil || code != http.StatusOK {
		t.Fatalf("fresh token: status %d, err %v, want 200", code, err)
	}

	fc.Advance(2 * time.Hour)

	if code, err := listResourceGroups(ctx, ts, p.SubscriptionID, token); err != nil || code != http.StatusUnauthorized {
		t.Fatalf("token expired on the provider clock: status %d, err %v, want 401", code, err)
	}
}

// TestUnknownOperationNeedsToken: under EnforceAuth the SDK's poll of an
// operation nobody issued gets the gate's 401 with a token the emulator does
// not accept, and ARM's 404 with one it does.
func TestUnknownOperationNeedsToken(t *testing.T) {
	srv := New(Drivers{EnforceAuth: true, Tokens: realTokens(), Operations: operations.New(config.RealClock{}, operations.Limits{})})
	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)

	for _, tc := range []struct {
		name, token, code string
		status            int
	}{
		{"refused token", "garbage", invalidTokenCode, http.StatusUnauthorized},
		{"accepted token", emulatorToken(t, srv, ts.Listener.Addr().String()), "NotFound", http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, err := arm.NewClient("asyncops", "v1.0.0", sdkconfig.AzureTokenCredential(tc.token),
				sdkconfig.AzureClientOptions(ts.URL, ts.Client()))
			if err != nil {
				t.Fatal(err)
			}

			req, err := runtime.NewRequest(t.Context(), http.MethodGet, runtime.JoinPaths(client.Endpoint(), "/subscriptions/sub-1",
				"/providers/Microsoft.Compute/locations/eastus/operationStatuses/nope")+"?api-version=2023-09-01")
			if err != nil {
				t.Fatal(err)
			}

			resp, err := client.Pipeline().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()

			var respErr *azcore.ResponseError
			if !errors.As(runtime.NewResponseError(resp), &respErr) || respErr.StatusCode != tc.status || respErr.ErrorCode != tc.code {
				t.Errorf("poll = %v, want %d %s", respErr, tc.status, tc.code)
			}
		})
	}
}

const (
	authTestSubscription = "11111111-2222-3333-4444-555555555555"
	armTokenAudience     = "https://management.azure.com"
)

// dataPlaneAuthEnv is a server with the data planes that keep keys of their own.
type dataPlaneAuthEnv struct {
	t   *testing.T
	srv *httptest.Server
	rg  string
}

func newDataPlaneAuthEnv(t *testing.T, enforce bool) *dataPlaneAuthEnv {
	t.Helper()

	d := DriversFrom(azureprovider.New(config.WithAzureSubscriptions(authTestSubscription)))
	d.EnforceAuth = enforce

	e := &dataPlaneAuthEnv{t: t, srv: httptest.NewTLSServer(New(d)), rg: "/subscriptions/" + authTestSubscription + "/resourceGroups/rg-1"}
	t.Cleanup(e.srv.Close)
	e.arm(http.MethodPut, "", "2021-04-01", `{"location":"eastus"}`)

	return e
}

// token returns an Entra token for audience.
func (e *dataPlaneAuthEnv) token(audience string) string {
	e.t.Helper()

	return jwtWith(e.t, map[string]any{"aud": audience, "oid": "user-1", "exp": time.Now().Add(time.Hour).Unix()})
}

// arm calls the Resource Manager on path below the resource group and returns the decoded answer.
func (e *dataPlaneAuthEnv) arm(method, path, version, body string) map[string]any {
	e.t.Helper()

	status, answer := e.call(method, e.srv.URL+e.rg+path+"?api-version="+version, body,
		map[string]string{"Authorization": "Bearer " + e.token(armTokenAudience), "Content-Type": "application/json"})
	if status >= http.StatusMultipleChoices {
		e.t.Fatalf("%s %s = %d: %s", method, path, status, answer)
	}

	out := map[string]any{}
	if err := json.Unmarshal([]byte(answer), &out); err != nil {
		e.t.Fatalf("%s %s: decode %q: %v", method, path, answer, err)
	}

	return out
}

// call sends a request to the server, whatever host target names.
func (e *dataPlaneAuthEnv) call(method, target, body string, header map[string]string) (status int, answer string) {
	e.t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), method, target, strings.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
	}

	for name, value := range header {
		req.Header.Set(name, value)
	}

	resp, err := e.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}

	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatal(err)
	}

	return resp.StatusCode, string(raw)
}

// Do implements policy.Transporter: the request keeps its host and goes to the server.
func (e *dataPlaneAuthEnv) Do(req *http.Request) (*http.Response, error) {
	out := req.Clone(req.Context())
	out.Host = req.URL.Host
	out.URL.Host = strings.TrimPrefix(e.srv.URL, "https://")

	return e.srv.Client().Do(out)
}

// sdkStatus is the HTTP status of an SDK call: 200 without an error, 0 for an error of another kind.
func sdkStatus(err error) int {
	if err == nil {
		return http.StatusOK
	}

	var re *azcore.ResponseError
	if errors.As(err, &re) {
		return re.StatusCode
	}

	return 0
}
