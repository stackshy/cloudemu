package gcp_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	"google.golang.org/api/option"
	storagev1 "google.golang.org/api/storage/v1"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	gcpprovider "github.com/stackshy/cloudemu/v2/providers/gcp"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	logdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	authProject = "proj"
	adminBearer = "admin-secret"
	authSAID    = "app-account"
	authSAEmail = "app-account@proj.iam.gserviceaccount.com"
	saBase      = "/v1/projects/proj/serviceAccounts"
	cloudScope  = "https://www.googleapis.com/auth/cloud-platform"
)

type authEnv struct {
	t     *testing.T
	ts    *httptest.Server
	cloud *gcpprovider.Provider
}

func newAuthEnv(t *testing.T, enforce bool) *authEnv {
	t.Helper()

	opts := []config.Option{config.WithProjectID(authProject)}
	if enforce {
		opts = append(opts, config.WithEnforceAuth())
	}

	cloud := cloudemu.NewGCP(opts...)
	env := &authEnv{t: t, cloud: cloud}
	env.ts = httptest.NewServer(env.newHandler())
	t.Cleanup(env.ts.Close)

	return env
}

// newHandler builds a fresh wire handler over the same provider, as a snapshot
// restore does: handler memory is new, the IAM driver state is not.
func (e *authEnv) newHandler() http.Handler {
	d := gcpserver.DriversFrom(e.cloud)
	d.AdminToken = adminBearer

	return gcpserver.New(d)
}

func (e *authEnv) call(method, path, bearer, body string) (int, http.Header, string) {
	e.t.Helper()

	req, err := http.NewRequest(method, e.ts.URL+path, strings.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
	}

	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}

	resp, err := e.ts.Client().Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()

	b, _ := io.ReadAll(resp.Body)

	return resp.StatusCode, resp.Header, string(b)
}

func (e *authEnv) mustOK(method, path, bearer, body string) string {
	e.t.Helper()

	code, _, out := e.call(method, path, bearer, body)
	if code != http.StatusOK {
		e.t.Fatalf("%s %s: %d %s", method, path, code, out)
	}

	return out
}

// createKeyFile makes the service account (once) and returns a new key's
// credentials file plus its id.
func (e *authEnv) createKeyFile() (keyJSON []byte, keyID string) {
	e.t.Helper()

	if code, _, _ := e.call(http.MethodGet, saBase+"/"+authSAEmail, adminBearer, ""); code != http.StatusOK {
		e.mustOK(http.MethodPost, saBase, adminBearer, `{"accountId":"`+authSAID+`"}`)
	}

	out := e.mustOK(http.MethodPost, saBase+"/"+authSAEmail+"/keys", adminBearer, "{}")

	var key struct {
		Name           string `json:"name"`
		PrivateKeyData string `json:"privateKeyData"`
	}
	if err := json.Unmarshal([]byte(out), &key); err != nil {
		e.t.Fatal(err)
	}

	raw, err := base64.StdEncoding.DecodeString(key.PrivateKeyData)
	if err != nil {
		e.t.Fatal(err)
	}

	return raw, key.Name[strings.LastIndex(key.Name, "/")+1:]
}

func (e *authEnv) httpCtx() context.Context {
	return context.WithValue(context.Background(), oauth2.HTTPClient, e.ts.Client())
}

// accessToken signs in with the key file the way a Google client library does.
func (e *authEnv) accessToken(keyJSON []byte) (*oauth2.Token, error) {
	cfg, err := google.JWTConfigFromJSON(keyJSON, cloudScope)
	if err != nil {
		e.t.Fatal(err)
	}

	return cfg.TokenSource(e.httpCtx()).Token()
}

func TestAuthGateRejectsMissingAndInvalidCredentials(t *testing.T) {
	env := newAuthEnv(t, true)

	tests := []struct {
		name   string
		bearer string
		header string
		want   string
	}{
		{"missing", "", "", "Request is missing required authentication credential."},
		{"garbage", "garbage", "", "Request had invalid authentication credentials."},
		{"unknown ya29", "ya29.c.unknown", "", "Request had invalid authentication credentials."},
		{"basic scheme", "", "Basic dXNlcjpwdw==", "Request is missing required authentication credential."},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req, _ := http.NewRequest(http.MethodGet, env.ts.URL+saBase, nil)

			switch {
			case tc.bearer != "":
				req.Header.Set("Authorization", "Bearer "+tc.bearer)
			case tc.header != "":
				req.Header.Set("Authorization", tc.header)
			}

			resp, err := env.ts.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()

			body, _ := io.ReadAll(resp.Body)

			if resp.StatusCode != http.StatusUnauthorized {
				t.Fatalf("status %d: %s", resp.StatusCode, body)
			}

			if got := resp.Header.Get("WWW-Authenticate"); got != `Bearer realm="https://accounts.google.com/"` {
				t.Fatalf("WWW-Authenticate %q", got)
			}

			var e struct {
				Error struct {
					Code    int    `json:"code"`
					Message string `json:"message"`
					Status  string `json:"status"`
				} `json:"error"`
			}
			if err := json.Unmarshal(body, &e); err != nil {
				t.Fatal(err)
			}

			if e.Error.Code != 401 || e.Error.Status != "UNAUTHENTICATED" || !strings.HasPrefix(e.Error.Message, tc.want) {
				t.Fatalf("unexpected 401 body: %s", body)
			}
		})
	}
}

func TestAuthGateAdminTokenAndExemptions(t *testing.T) {
	env := newAuthEnv(t, true)

	if code, _, body := env.call(http.MethodGet, saBase, adminBearer, ""); code != http.StatusOK {
		t.Fatalf("admin token rejected: %d %s", code, body)
	}

	exempt := []struct{ method, path string }{
		{http.MethodPost, "/token"},
		{http.MethodPost, "/oauth2/v4/token"},
		{http.MethodPost, "/oauth2.googleapis.com/token"}, // alias path rewritten to /token
		{http.MethodGet, "/$discovery/rest?version=v1"},
		{http.MethodGet, "/discovery/v1/apis/storage/v1/rest"},
		{http.MethodGet, "/service_accounts/v1/metadata/x509/" + authSAEmail},
		{http.MethodGet, "/www.googleapis.com/service_accounts/v1/jwk/" + authSAEmail},
		{http.MethodGet, "/_cloudemu/health"},
	}

	for _, tc := range exempt {
		code, _, body := env.call(tc.method, tc.path, "", "")
		if code == http.StatusUnauthorized {
			t.Errorf("%s %s should not need a token: %s", tc.method, tc.path, body)
		}
	}

	// Look-alikes stay gated: unverified signed-URL parameters, a token path with
	// a method the token endpoint does not serve, non-canonical and prefix tricks.
	gated := []struct{ method, path string }{
		{http.MethodGet, "/some-bucket/obj"},
		{http.MethodGet, "/storage/v1/b?project=p&X-Goog-Signature=abc"},
		{http.MethodGet, "/some-bucket/obj?GoogleAccessId=a%40b.c&Signature=zzz&Expires=1"},
		{http.MethodGet, "/tokens"},
		{http.MethodGet, "/token"},
		{http.MethodGet, "/oauth2/v4/token"},
		{http.MethodDelete, "/oauth2/v3/token"},
		{http.MethodGet, "/discovery/v1/apisFOO"},
		{http.MethodPost, "/service_accounts/v1/metadata/x509/" + authSAEmail},
		{http.MethodGet, "/service_accounts/v1/metadata/pkcs12/" + authSAEmail},
		{http.MethodPost, saBase + "/" + authSAEmail + ":signJwt"},
		{http.MethodGet, "/discovery/v1/apis/../../storage/v1/b"},
		{http.MethodGet, "/storage/v1/b"},
	}

	for _, tc := range gated {
		if code, _, _ := env.call(tc.method, tc.path, "", ""); code != http.StatusUnauthorized {
			t.Errorf("%s %s = %d, want 401", tc.method, tc.path, code)
		}
	}
}

func TestEnforceAuthOffInstallsNoGate(t *testing.T) {
	env := newAuthEnv(t, false)

	if code, _, body := env.call(http.MethodGet, saBase, "", ""); code != http.StatusOK {
		t.Fatalf("unauthenticated request failed with enforce-auth off: %d %s", code, body)
	}

	if code, _, body := env.call(http.MethodPost, "/token", "", ""); code != http.StatusBadRequest ||
		!strings.Contains(body, "invalid_request") {
		t.Fatalf("/token not served with enforce-auth off: %d %s", code, body)
	}

	keyJSON, _ := env.createKeyFile()

	tok, err := env.accessToken(keyJSON)
	if err != nil {
		t.Fatalf("token exchange with enforce-auth off: %v", err)
	}

	if tok.AccessToken == "" {
		t.Fatal("empty token")
	}
}

func TestKeyFileSignsInAndWorksThroughGate(t *testing.T) {
	env := newAuthEnv(t, true)
	keyJSON, keyID := env.createKeyFile()

	creds, err := google.CredentialsFromJSON(env.httpCtx(), keyJSON, cloudScope)
	if err != nil {
		t.Fatalf("key file does not parse as Google credentials: %v", err)
	}

	if creds.ProjectID != authProject {
		t.Fatalf("project %q", creds.ProjectID)
	}

	var kf struct {
		PrivateKeyID string `json:"private_key_id"`
		TokenURI     string `json:"token_uri"`
		ClientEmail  string `json:"client_email"`
	}
	if err := json.Unmarshal(keyJSON, &kf); err != nil {
		t.Fatal(err)
	}

	if kf.TokenURI != env.ts.URL+"/token" || kf.PrivateKeyID != keyID || kf.ClientEmail != authSAEmail {
		t.Fatalf("key file fields: %+v", kf)
	}

	tok, err := env.accessToken(keyJSON)
	if err != nil {
		t.Fatalf("sign-in: %v", err)
	}

	if !strings.HasPrefix(tok.AccessToken, "ya29.") || time.Until(tok.Expiry) < 55*time.Minute {
		t.Fatalf("token %+v", tok)
	}

	if code, _, body := env.call(http.MethodGet, saBase, tok.AccessToken, ""); code != http.StatusOK {
		t.Fatalf("issued token rejected: %d %s", code, body)
	}

	// keys.get and keys.list never return the private key.
	for _, p := range []string{saBase + "/" + authSAEmail + "/keys/" + keyID, saBase + "/" + authSAEmail + "/keys"} {
		if out := env.mustOK(http.MethodGet, p, tok.AccessToken, ""); strings.Contains(out, "privateKeyData") {
			t.Fatalf("GET %s leaked privateKeyData: %s", p, out)
		}
	}
}

func TestKeyLifecycleAffectsSignIn(t *testing.T) {
	env := newAuthEnv(t, true)
	keyJSON, keyID := env.createKeyFile()
	keyPath := saBase + "/" + authSAEmail + "/keys/" + keyID

	env.mustOK(http.MethodPost, keyPath+":disable", adminBearer, "{}")

	if _, err := env.accessToken(keyJSON); err == nil || !strings.Contains(err.Error(), "invalid_grant") {
		t.Fatalf("disabled key signed in: %v", err)
	}

	env.mustOK(http.MethodPost, keyPath+":enable", adminBearer, "{}")

	if _, err := env.accessToken(keyJSON); err != nil {
		t.Fatalf("re-enabled key: %v", err)
	}

	env.mustOK(http.MethodDelete, keyPath, adminBearer, "")

	if _, err := env.accessToken(keyJSON); err == nil {
		t.Fatal("deleted key signed in")
	}
}

func TestDeletedAndDisabledAccountCannotSignIn(t *testing.T) {
	env := newAuthEnv(t, true)
	keyJSON, _ := env.createKeyFile()

	env.mustOK(http.MethodPost, saBase+"/"+authSAEmail+":disable", adminBearer, "{}")

	if _, err := env.accessToken(keyJSON); err == nil {
		t.Fatal("disabled account signed in")
	}

	env.mustOK(http.MethodPost, saBase+"/"+authSAEmail+":enable", adminBearer, "{}")

	if _, err := env.accessToken(keyJSON); err != nil {
		t.Fatalf("re-enabled account: %v", err)
	}

	env.mustOK(http.MethodDelete, saBase+"/"+authSAEmail, adminBearer, "")

	if _, err := env.accessToken(keyJSON); err == nil || !strings.Contains(err.Error(), "invalid_grant") {
		t.Fatalf("deleted account signed in: %v", err)
	}
}

func TestSelfSignedJWTFollowsKeyState(t *testing.T) {
	env := newAuthEnv(t, true)
	keyJSON, keyID := env.createKeyFile()
	keyPath := saBase + "/" + authSAEmail + "/keys/" + keyID

	src, err := google.JWTAccessTokenSourceFromJSON(keyJSON, "https://iam.googleapis.com/")
	if err != nil {
		t.Fatal(err)
	}

	tok, err := src.Token()
	if err != nil {
		t.Fatal(err)
	}

	if code, _, body := env.call(http.MethodGet, saBase, tok.AccessToken, ""); code != http.StatusOK {
		t.Fatalf("self-signed JWT rejected: %d %s", code, body)
	}

	env.mustOK(http.MethodPost, keyPath+":disable", adminBearer, "{}")

	if code, _, _ := env.call(http.MethodGet, saBase, tok.AccessToken, ""); code != http.StatusUnauthorized {
		t.Fatalf("JWT accepted after key disable: %d", code)
	}

	env.mustOK(http.MethodPost, keyPath+":enable", adminBearer, "{}")

	if code, _, _ := env.call(http.MethodGet, saBase, tok.AccessToken, ""); code != http.StatusOK {
		t.Fatalf("JWT rejected after key enable: %d", code)
	}

	env.mustOK(http.MethodDelete, saBase+"/"+authSAEmail, adminBearer, "")

	if code, _, _ := env.call(http.MethodGet, saBase, tok.AccessToken, ""); code != http.StatusUnauthorized {
		t.Fatalf("JWT accepted after account delete: %d", code)
	}
}

// A key created before a snapshot restore (new handler, same persisted driver)
// still signs in: the verification key comes from the IAM driver, not handler
// memory.
func TestKeySurvivesHandlerRebuild(t *testing.T) {
	env := newAuthEnv(t, true)
	keyJSON, _ := env.createKeyFile()

	env.ts.Config.Handler = env.newHandler()

	if _, err := env.accessToken(keyJSON); err != nil {
		t.Fatalf("key stopped working after rebuild: %v", err)
	}
}

func TestGenerateAccessToken(t *testing.T) {
	env := newAuthEnv(t, true)
	env.createKeyFile()

	path := saBase + "/" + authSAEmail + ":generateAccessToken"
	missing := saBase + "/ghost@proj.iam.gserviceaccount.com:generateAccessToken"

	tests := []struct {
		name string
		path string
		body string
		want int
		frag string
	}{
		{"scope required", path, `{}`, 400, "INVALID_ARGUMENT"},
		{"invalid scope", path, `{"scope":["not-a-scope"]}`, 400, "INVALID_ARGUMENT"},
		{"lifetime too long", path, `{"scope":["` + cloudScope + `"],"lifetime":"7200s"}`, 400, "INVALID_ARGUMENT"},
		{"unknown account", missing, `{"scope":["` + cloudScope + `"]}`, 403, "PERMISSION_DENIED"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code, _, out := env.call(http.MethodPost, tc.path, adminBearer, tc.body)
			if code != tc.want || !strings.Contains(out, tc.frag) {
				t.Fatalf("%d %s", code, out)
			}
		})
	}

	out := env.mustOK(http.MethodPost, path, adminBearer, `{"scope":["`+cloudScope+`"],"lifetime":"1800s"}`)

	var tok struct {
		AccessToken string `json:"accessToken"`
		ExpireTime  string `json:"expireTime"`
	}
	if err := json.Unmarshal([]byte(out), &tok); err != nil {
		t.Fatal(err)
	}

	exp, err := time.Parse(time.RFC3339, tok.ExpireTime)
	if err != nil || time.Until(exp) > 31*time.Minute || time.Until(exp) < 29*time.Minute {
		t.Fatalf("expireTime %q (%v)", tok.ExpireTime, err)
	}

	if code, _, body := env.call(http.MethodGet, saBase, tok.AccessToken, ""); code != http.StatusOK {
		t.Fatalf("generated token rejected by the gate: %d %s", code, body)
	}

	env.mustOK(http.MethodPost, saBase+"/"+authSAEmail+":disable", adminBearer, "{}")

	if code, _, out := env.call(http.MethodPost, path, adminBearer, `{"scope":["`+cloudScope+`"]}`); code != 400 ||
		!strings.Contains(out, "FAILED_PRECONDITION") {
		t.Fatalf("disabled account: %d %s", code, out)
	}
}

// signJwt lets a caller act as the account without a key file: the JWT is a
// valid bearer and a valid jwt-bearer assertion, also after a snapshot restore.
func TestSignedJwtSignsIn(t *testing.T) {
	env := newAuthEnv(t, true)
	env.mustOK(http.MethodPost, saBase, adminBearer, `{"accountId":"`+authSAID+`"}`)

	now := time.Now().Unix()
	sign := func(aud string) (jwt, kid string) {
		claims := fmt.Sprintf(`{"iss":%q,"sub":%q,"aud":%q,"scope":%q,"iat":%d,"exp":%d}`,
			authSAEmail, authSAEmail, aud, cloudScope, now, now+3600)
		body, _ := json.Marshal(map[string]string{"payload": claims})
		out := env.mustOK(http.MethodPost, "/v1/projects/-/serviceAccounts/"+authSAEmail+":signJwt", adminBearer, string(body))

		var got struct{ KeyID, SignedJwt string }
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatal(err)
		}

		return got.SignedJwt, got.KeyID
	}

	jwt, kid := sign("https://storage.googleapis.com/")
	env.mustOK(http.MethodGet, saBase, jwt, "")

	assertion, _ := sign("https://oauth2.googleapis.com/token")
	form := url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"}, "assertion": {assertion}}

	resp, err := env.ts.Client().PostForm(env.ts.URL+"/token", form)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("token exchange: %d %s", resp.StatusCode, b)
	}

	snap, err := snapshottest.Take(context.Background(), env.cloud.IAM, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	restored := newAuthEnv(t, true)
	if err := restored.cloud.IAM.Restore(context.Background(), snap); err != nil {
		t.Fatal(err)
	}

	env = restored
	env.mustOK(http.MethodGet, saBase, jwt, "")

	if _, again := sign("x"); again != kid {
		t.Fatalf("key id after restore = %s, want %s", again, kid)
	}
}

// signJwt caps exp at 12 hours. A payload that spells the claim "Exp" has no exp
// claim, so the signed JWT must not work as a long-lived bearer.
func TestSignedJwtCannotSkipExpLimit(t *testing.T) {
	env := newAuthEnv(t, true)
	env.mustOK(http.MethodPost, saBase, adminBearer, `{"accountId":"`+authSAID+`"}`)

	claims := fmt.Sprintf(`{"iss":%q,"sub":%q,"Exp":%d}`, authSAEmail, authSAEmail, time.Now().AddDate(10, 0, 0).Unix())
	body, _ := json.Marshal(map[string]string{"payload": claims})
	out := env.mustOK(http.MethodPost, "/v1/projects/-/serviceAccounts/"+authSAEmail+":signJwt", adminBearer, string(body))

	var got struct{ SignedJwt string }
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}

	if code, _, _ := env.call(http.MethodGet, saBase, got.SignedJwt, ""); code != http.StatusUnauthorized {
		t.Fatalf("JWT with a 10 year Exp as bearer = %d, want 401", code)
	}
}

// A new account that reuses a deleted account's email is another account: the
// old key file, JWTs signed with the old key and issued tokens do not work for it.
func TestRecreatedAccountRejectsOldCredentials(t *testing.T) {
	env := newAuthEnv(t, true)
	keyJSON, _ := env.createKeyFile()

	src, err := google.JWTAccessTokenSourceFromJSON(keyJSON, "https://iam.googleapis.com/")
	if err != nil {
		t.Fatal(err)
	}

	jwt, err := src.Token()
	if err != nil {
		t.Fatal(err)
	}

	issued, err := env.accessToken(keyJSON)
	if err != nil {
		t.Fatal(err)
	}

	env.mustOK(http.MethodGet, saBase, jwt.AccessToken, "")
	env.mustOK(http.MethodDelete, saBase+"/"+authSAEmail, adminBearer, "")

	// Undelete brings the same account back, so its token works again.
	env.mustOK(http.MethodPost, saBase+"/"+authSAEmail+":undelete", adminBearer, "{}")
	env.mustOK(http.MethodGet, saBase, issued.AccessToken, "")

	env.mustOK(http.MethodDelete, saBase+"/"+authSAEmail, adminBearer, "")
	env.mustOK(http.MethodPost, saBase, adminBearer, `{"accountId":"`+authSAID+`"}`)

	if code, _, _ := env.call(http.MethodGet, saBase, issued.AccessToken, ""); code != http.StatusUnauthorized {
		t.Errorf("old access token on the re-created account = %d, want 401", code)
	}

	if code, _, _ := env.call(http.MethodGet, saBase, jwt.AccessToken, ""); code != http.StatusUnauthorized {
		t.Errorf("old JWT on the re-created account = %d, want 401", code)
	}

	if _, err := env.accessToken(keyJSON); err == nil {
		t.Error("old key file signed in to the re-created account")
	}
}

// A real Google SDK client with a key file creates a bucket through the gate;
// the same call without credentials is a 401.
func TestStorageSDKWithKeyFileThroughGate(t *testing.T) {
	env := newAuthEnv(t, true)
	keyJSON, _ := env.createKeyFile()
	ctx := env.httpCtx()

	svc, err := storagev1.NewService(ctx,
		option.WithCredentialsJSON(keyJSON),
		option.WithEndpoint(env.ts.URL+"/storage/v1/"))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := svc.Buckets.Insert(authProject, &storagev1.Bucket{Name: "auth-bucket"}).Context(ctx).Do(); err != nil {
		t.Fatalf("create bucket with credentials: %v", err)
	}

	list, err := svc.Buckets.List(authProject).Context(ctx).Do()
	if err != nil || len(list.Items) != 1 {
		t.Fatalf("list: %v %+v", err, list)
	}

	anon, err := storagev1.NewService(ctx, option.WithoutAuthentication(),
		option.WithHTTPClient(env.ts.Client()), option.WithEndpoint(env.ts.URL+"/storage/v1/"))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := anon.Buckets.List(authProject).Context(ctx).Do(); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("anonymous list should be 401: %v", err)
	}
}

func TestIssuedTokenStopsWhenAccountDisabledOrDeleted(t *testing.T) {
	env := newAuthEnv(t, true)
	keyJSON, _ := env.createKeyFile()

	tok, err := env.accessToken(keyJSON)
	if err != nil {
		t.Fatalf("sign-in: %v", err)
	}

	env.mustOK(http.MethodPost, saBase+"/"+authSAEmail+":disable", adminBearer, "{}")

	if code, _, _ := env.call(http.MethodGet, saBase, tok.AccessToken, ""); code != http.StatusUnauthorized {
		t.Fatalf("token of a disabled account = %d, want 401", code)
	}

	env.mustOK(http.MethodPost, saBase+"/"+authSAEmail+":enable", adminBearer, "{}")

	if code, _, body := env.call(http.MethodGet, saBase, tok.AccessToken, ""); code != http.StatusOK {
		t.Fatalf("token after re-enable = %d %s", code, body)
	}

	env.mustOK(http.MethodDelete, saBase+"/"+authSAEmail, adminBearer, "")

	if code, _, _ := env.call(http.MethodGet, saBase, tok.AccessToken, ""); code != http.StatusUnauthorized {
		t.Fatalf("token of a deleted account = %d, want 401", code)
	}
}

// getStatus sends a GET, with bearer in the Authorization header when set.
func (e *authEnv) getStatus(path, bearer string) (int, string) {
	e.t.Helper()

	code, _, body := e.call(http.MethodGet, path, bearer, "")

	return code, body
}

// Google takes the access token in the access_token query parameter too.
func TestAuthGateAcceptsAccessTokenQueryParameter(t *testing.T) {
	env := newAuthEnv(t, true)
	keyJSON, _ := env.createKeyFile()

	tok, err := env.accessToken(keyJSON)
	if err != nil {
		t.Fatal(err)
	}

	query := func(token string) string { return saBase + "?access_token=" + url.QueryEscape(token) }

	for _, tc := range []struct {
		name, path, header string
		want               int
		frag               string
	}{
		{"valid", query(tok.AccessToken), "", http.StatusOK, authSAEmail},
		{"valid on Cloud Storage", "/storage/v1/b?project=proj&access_token=" + tok.AccessToken, "", http.StatusOK, "storage#buckets"},
		{"unknown token", query("bad"), "", http.StatusUnauthorized, "invalid authentication credentials"},
		{"empty token", query(""), "", http.StatusUnauthorized, "missing required authentication credential"},
		{"the header wins", query(tok.AccessToken), "bad", http.StatusUnauthorized, "invalid authentication credentials"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if code, body := env.getStatus(tc.path, tc.header); code != tc.want || !strings.Contains(body, tc.frag) {
				t.Fatalf("GET = %d %s, want %d with %q", code, body, tc.want, tc.frag)
			}
		})
	}
}

// TestAuditLogNamesTheSignedInCaller: with auth on, an audit entry names the
// service account that made the call. The admin token is no account.
func TestAuditLogNamesTheSignedInCaller(t *testing.T) {
	env := newAuthEnv(t, true)
	keyJSON, _ := env.createKeyFile()

	tok, err := env.accessToken(keyJSON)
	if err != nil {
		t.Fatalf("sign-in: %v", err)
	}

	env.mustOK(http.MethodPut, "/v1/projects/"+authProject+"/topics/by-account", tok.AccessToken, "{}")
	env.mustOK(http.MethodPut, "/v1/projects/"+authProject+"/topics/by-admin", adminBearer, "{}")

	events, err := env.cloud.CloudLogging.GetLogEvents(scope.WithProject(context.Background(), authProject),
		&logdriver.LogQueryInput{LogGroup: auditLogName})
	if err != nil {
		t.Fatalf("read audit log: %v", err)
	}

	want := map[string]string{"by-account": authSAEmail, "by-admin": "cloudemu@localhost"}

	for i := range events {
		for topic, caller := range want {
			if !strings.Contains(events[i].Message, "topics/"+topic+`"`) {
				continue
			}

			if !strings.Contains(events[i].Message, `"principalEmail":"`+caller+`"`) {
				t.Errorf("entry of %s does not name %s: %s", topic, caller, events[i].Message)
			}

			delete(want, topic)
		}
	}

	if len(want) != 0 {
		t.Errorf("no audit entry for %v", want)
	}
}
