package oauth_test

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	oauthprov "github.com/stackshy/cloudemu/v2/providers/gcp/oauth"
	"github.com/stackshy/cloudemu/v2/server/authctx"
	"github.com/stackshy/cloudemu/v2/server/gcp/oauth"
	"github.com/stackshy/cloudemu/v2/server/wire/oauth2"
)

const (
	saEmail   = "app@proj.iam.gserviceaccount.com"
	grantType = "urn:ietf:params:oauth:grant-type:jwt-bearer"
	rsaBits   = 2048
	emuHost   = "emu.test"
	apiAud    = "https://storage.googleapis.com/"

	cloudScope = "https://www.googleapis.com/auth/cloud-platform"
)

// fakeDir is an in-memory Directory: one account with keys by id.
type fakeDir struct {
	mu          sync.Mutex
	keys        map[string]*rsa.PublicKey
	accountGone bool
	accountOff  bool
	keyOff      map[string]bool
	validateErr error
	afterLookup func() // runs once, after the first lookup was answered
}

func (f *fakeDir) VerificationKeys(ctx context.Context, email, kid string) ([]*rsa.PublicKey, error) {
	keys, err := f.lookup(ctx, email, kid)

	if hook := f.afterLookup; hook != nil {
		f.afterLookup = nil
		hook()
	}

	return keys, err
}

// ValidateTokenRequest knows one scope and no ID tokens.
func (f *fakeDir) ValidateTokenRequest(_ context.Context, scopes, targetAudience string) error {
	if targetAudience != "" {
		return cerrors.NewReason(cerrors.Unimplemented, oauth2.InvalidRequest, "cloudemu does not issue ID tokens.")
	}

	if scopes != cloudScope {
		return cerrors.NewReason(cerrors.InvalidArgument, oauth2.InvalidScope, "bad scope")
	}

	return f.validateErr
}

func (f *fakeDir) lookup(_ context.Context, email, kid string) ([]*rsa.PublicKey, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	switch {
	case email != saEmail || f.accountGone:
		return nil, oauth.ErrAccountNotFound
	case f.accountOff:
		return nil, oauth.ErrAccountDisabled
	}

	var out []*rsa.PublicKey

	for id, k := range f.keys {
		if kid != "" && id != kid {
			continue
		}

		if f.keyOff[id] {
			if kid != "" {
				return nil, oauth.ErrKeyDisabled
			}

			continue
		}

		out = append(out, k)
	}

	if len(out) == 0 {
		return nil, oauth.ErrKeyNotFound
	}

	return out, nil
}

type fixture struct {
	dir    *fakeDir
	key    *rsa.PrivateKey
	clock  *config.FakeClock
	tokens *oauthprov.Mock
	auth   *oauth.Authenticator
	srv    http.Handler
}

func newFixture(t *testing.T) *fixture {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, rsaBits)
	if err != nil {
		t.Fatal(err)
	}

	clock := config.NewFakeClock(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	dir := &fakeDir{keys: map[string]*rsa.PublicKey{"kid1": &key.PublicKey}, keyOff: map[string]bool{}}
	tokens := oauthprov.New(config.NewOptions(config.WithClock(clock)))

	return &fixture{
		dir: dir, key: key, clock: clock, tokens: tokens,
		auth: oauth.NewAuthenticator(tokens, dir, "admintok", clock),
		srv:  oauth.NewHandler(tokens, dir, clock),
	}
}

func b64(v any) string {
	raw, _ := json.Marshal(v)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func (f *fixture) sign(kid string, claims map[string]any) string {
	return signWith(f.key, kid, claims)
}

func signWith(key *rsa.PrivateKey, kid string, claims map[string]any) string {
	signing := b64(map[string]string{"alg": "RS256", "typ": "JWT", "kid": kid}) + "." + b64(claims)
	digest := sha256.Sum256([]byte(signing))
	sig, _ := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])

	return signing + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func (f *fixture) claims(mod func(map[string]any)) map[string]any {
	now := f.clock.Now().Unix()
	c := map[string]any{
		"iss": saEmail, "sub": saEmail, "aud": "https://oauth2.googleapis.com/token",
		"scope": cloudScope, "iat": now, "exp": now + 3600,
	}

	if mod != nil {
		mod(c)
	}

	return c
}

func (f *fixture) post(form url.Values, contentType string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "http://emu.test/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", contentType)

	rec := httptest.NewRecorder()
	f.srv.ServeHTTP(rec, req)

	return rec
}

func (f *fixture) exchange(assertion string) *httptest.ResponseRecorder {
	return f.post(url.Values{"grant_type": {grantType}, "assertion": {assertion}}, "application/x-www-form-urlencoded")
}

func errCode(t *testing.T, rec *httptest.ResponseRecorder) (code, desc string) {
	t.Helper()

	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("not an OAuth error body: %s", rec.Body.String())
	}

	return body["error"], body["error_description"]
}

func TestTokenEndpointIssuesWorkingToken(t *testing.T) {
	f := newFixture(t)

	rec := f.exchange(f.sign("kid1", f.claims(nil)))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}

	var tok struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
		TokenType   string `json:"token_type"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &tok); err != nil {
		t.Fatal(err)
	}

	if tok.ExpiresIn != 3599 || tok.TokenType != "Bearer" || !strings.HasPrefix(tok.AccessToken, "ya29.") {
		t.Fatalf("unexpected token response: %+v", tok)
	}

	p, ok := f.auth.Authenticate(context.Background(), emuHost, tok.AccessToken)
	if !ok || p.Kind != authctx.GCPServiceAccount || p.Email != saEmail {
		t.Fatalf("issued token did not authenticate as the account: %+v ok=%v", p, ok)
	}

	f.clock.Advance(time.Hour + time.Second)

	if _, ok := f.auth.Authenticate(context.Background(), emuHost, tok.AccessToken); ok {
		t.Fatal("expired token still authenticates")
	}
}

// The account is deleted and re-created after its key was looked up: the exchange
// must not hand out a token for the new account, and must leave none behind.
func TestTokenEndpointRefusesKeyDroppedDuringExchange(t *testing.T) {
	f := newFixture(t)

	kept, err := f.tokens.IssueAccessToken(context.Background(), "other@proj.iam.gserviceaccount.com", time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	f.dir.afterLookup = func() {
		f.dir.mu.Lock()
		delete(f.dir.keys, "kid1")
		f.dir.mu.Unlock()
		f.tokens.RevokeAccountTokens(context.Background(), saEmail)
	}

	rec := f.exchange(f.sign("kid1", f.claims(nil)))
	if code, _ := errCode(t, rec); rec.Code != http.StatusBadRequest || code != "invalid_grant" {
		t.Fatalf("exchange with a dropped key = %d %s, want 400 invalid_grant", rec.Code, code)
	}

	if _, err := f.tokens.AccessToken(context.Background(), kept.Token); err != nil {
		t.Fatalf("the other account's token: %v", err)
	}

	if n := heldTokens(t, f.tokens); n != 1 {
		t.Fatalf("%d tokens are held, want only the other account's", n)
	}
}

func TestTokenEndpointRejections(t *testing.T) {
	other, _ := rsa.GenerateKey(rand.Reader, rsaBits)

	tests := []struct {
		name     string
		mutate   func(f *fixture)
		assert   func(f *fixture) string
		status   int
		wantCode string
		wantDesc string
	}{
		{"bad signature", nil, func(f *fixture) string { return signWith(other, "kid1", f.claims(nil)) },
			400, "invalid_grant", "Invalid JWT Signature."},
		{"garbage", nil, func(*fixture) string { return "not.a.jwt" }, 400, "invalid_grant", "Invalid JWT Signature."},
		{"expired", nil, func(f *fixture) string {
			return f.sign("kid1", f.claims(func(c map[string]any) {
				n := f.clock.Now().Unix()
				c["iat"], c["exp"] = n-7200, n-3600
			}))
		}, 400, "invalid_grant", "short-lived"},
		{"too long", nil, func(f *fixture) string {
			return f.sign("kid1", f.claims(func(c map[string]any) { c["exp"] = f.clock.Now().Unix() + 7200 }))
		}, 400, "invalid_grant", "short-lived"},
		{"aud mismatch", nil, func(f *fixture) string {
			return f.sign("kid1", f.claims(func(c map[string]any) { c["aud"] = "https://example.com/token" }))
		}, 400, "invalid_grant", "Audience"},
		{"refused scope", nil, func(f *fixture) string {
			return f.sign("kid1", f.claims(func(c map[string]any) { delete(c, "scope") }))
		}, 400, "invalid_scope", "bad scope"},
		{"id token target_audience", nil, func(f *fixture) string {
			return f.sign("kid1", f.claims(func(c map[string]any) {
				delete(c, "scope")
				c["target_audience"] = "https://service.run.app"
			}))
		}, 400, "invalid_request", "ID tokens"},
		{"validation unavailable", func(f *fixture) {
			f.dir.validateErr = cerrors.New(cerrors.Unavailable, "IAM unavailable")
		}, func(f *fixture) string { return f.sign("kid1", f.claims(nil)) }, 503, "temporarily_unavailable", "IAM unavailable"},
		{"internal validation error", func(f *fixture) {
			f.dir.validateErr = cerrors.New(cerrors.Internal, "IAM failure")
		}, func(f *fixture) string { return f.sign("kid1", f.claims(nil)) }, 500, "server_error", "IAM failure"},
		{"sub differs from iss", nil, func(f *fixture) string {
			return f.sign("kid1", f.claims(func(c map[string]any) { c["sub"] = "someone@else.com" }))
		}, 401, "unauthorized_client", "unauthorized"},
		{"disabled key", func(f *fixture) { f.dir.keyOff["kid1"] = true },
			func(f *fixture) string { return f.sign("kid1", f.claims(nil)) }, 400, "invalid_grant", "Invalid JWT Signature."},
		{"deleted account", func(f *fixture) { f.dir.accountGone = true },
			func(f *fixture) string { return f.sign("kid1", f.claims(nil)) }, 400, "invalid_grant", "account not found"},
		{"unknown kid", nil, func(f *fixture) string { return f.sign("nope", f.claims(nil)) },
			400, "invalid_grant", "Invalid JWT Signature."},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			if tc.mutate != nil {
				tc.mutate(f)
			}

			rec := f.exchange(tc.assert(f))
			if rec.Code != tc.status {
				t.Fatalf("status %d, want %d: %s", rec.Code, tc.status, rec.Body.String())
			}

			code, desc := errCode(t, rec)
			if code != tc.wantCode || !strings.Contains(desc, tc.wantDesc) {
				t.Fatalf("got %s / %q, want %s / %q", code, desc, tc.wantCode, tc.wantDesc)
			}
		})
	}
}

func TestTokenEndpointRequestShape(t *testing.T) {
	f := newFixture(t)
	jwt := f.sign("kid1", f.claims(nil))

	tests := []struct {
		name        string
		form        url.Values
		contentType string
		wantCode    string
	}{
		{"json body", url.Values{"grant_type": {grantType}, "assertion": {jwt}}, "application/json", "invalid_request"},
		{"wrong grant", url.Values{"grant_type": {"client_credentials"}, "assertion": {jwt}},
			"application/x-www-form-urlencoded", "unsupported_grant_type"},
		{"no assertion", url.Values{"grant_type": {grantType}}, "application/x-www-form-urlencoded", "invalid_request"},
		{"no grant", url.Values{"assertion": {jwt}}, "application/x-www-form-urlencoded", "invalid_request"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := f.post(tc.form, tc.contentType)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status %d", rec.Code)
			}

			if code, _ := errCode(t, rec); code != tc.wantCode {
				t.Fatalf("error %q, want %q", code, tc.wantCode)
			}
		})
	}
}

func TestTokenEndpointMatchesOnlyPostToTokenPaths(t *testing.T) {
	f := newFixture(t)
	h := oauth.NewHandler(f.tokens, f.dir, f.clock)

	for _, tc := range []struct {
		method, path string
		want         bool
	}{
		{http.MethodPost, "/token", true},
		{http.MethodPost, "/oauth2/v4/token", true},
		{http.MethodPost, "/oauth2/v3/token", true},
		{http.MethodGet, "/token", false},
		{http.MethodPost, "/bucket/token", false},
	} {
		if got := servetest.Claims(h, httptest.NewRequest(tc.method, tc.path, nil)); got != tc.want {
			t.Errorf("%s %s: Matches=%v want %v", tc.method, tc.path, got, tc.want)
		}
	}
}

func TestAuthenticateAdminAndGarbage(t *testing.T) {
	f := newFixture(t)

	p, ok := f.auth.Authenticate(context.Background(), emuHost, "admintok")
	if !ok || p.Kind != authctx.GCPAdmin || p.Email != "" {
		t.Fatalf("admin token: %+v %v", p, ok)
	}

	for _, tok := range []string{"", "garbage", "ya29.c.unknown", "a.b.c", "admintok2"} {
		if _, ok := f.auth.Authenticate(context.Background(), emuHost, tok); ok {
			t.Errorf("token %q authenticated", tok)
		}
	}

	noAdmin := oauth.NewAuthenticator(f.tokens, f.dir, "", f.clock)
	if _, ok := noAdmin.Authenticate(context.Background(), emuHost, ""); ok {
		t.Fatal("empty token authenticated against empty admin token")
	}
}

func TestSelfSignedJWTBearer(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	jwt := f.sign("kid1", f.claims(func(c map[string]any) { c["aud"] = apiAud }))

	if p, ok := f.auth.Authenticate(ctx, emuHost, jwt); !ok || p.Email != saEmail {
		t.Fatalf("self-signed JWT rejected: %+v %v", p, ok)
	}

	other, _ := rsa.GenerateKey(rand.Reader, rsaBits)
	if _, ok := f.auth.Authenticate(ctx, emuHost, signWith(other, "kid1", f.claims(func(c map[string]any) { c["aud"] = apiAud }))); ok {
		t.Fatal("JWT signed with a foreign key accepted")
	}

	if _, ok := f.auth.Authenticate(ctx, emuHost, f.sign("kid1", f.claims(func(c map[string]any) { c["aud"], c["sub"] = apiAud, "x@y.z" }))); ok {
		t.Fatal("JWT with sub != iss accepted")
	}

	// Verified again on every call: disabling the key, the account or deleting
	// the account takes effect immediately, there is no cached acceptance.
	f.dir.keyOff["kid1"] = true

	if _, ok := f.auth.Authenticate(ctx, emuHost, jwt); ok {
		t.Fatal("JWT accepted after its key was disabled")
	}

	f.dir.keyOff["kid1"] = false
	f.dir.accountOff = true

	if _, ok := f.auth.Authenticate(ctx, emuHost, jwt); ok {
		t.Fatal("JWT accepted after its account was disabled")
	}

	f.dir.accountOff = false
	f.dir.accountGone = true

	if _, ok := f.auth.Authenticate(ctx, emuHost, jwt); ok {
		t.Fatal("JWT accepted after its account was deleted")
	}

	f.dir.accountGone = false

	if _, ok := f.auth.Authenticate(ctx, emuHost, jwt); !ok {
		t.Fatal("JWT rejected after the account came back")
	}

	f.clock.Advance(2 * time.Hour)

	if _, ok := f.auth.Authenticate(ctx, emuHost, jwt); ok {
		t.Fatal("expired JWT accepted")
	}
}

// JWT claim names are case-sensitive, so a look-alike name is an unknown claim
// and never stands in for the real one.
func TestJWTClaimNamesAreCaseSensitive(t *testing.T) {
	for _, tc := range []struct{ claim, alias string }{{"exp", "Exp"}, {"exp", "EXP"}, {"iss", "Iss"}, {"sub", "SUB"}} {
		t.Run(tc.alias, func(t *testing.T) {
			f := newFixture(t)
			sign := func(aud string) string {
				return f.sign("kid1", f.claims(func(c map[string]any) {
					c["aud"] = aud
					c[tc.alias] = c[tc.claim]
					delete(c, tc.claim)
				}))
			}

			if _, ok := f.auth.Authenticate(context.Background(), emuHost, sign(apiAud)); ok {
				t.Errorf("bearer with %s instead of %s accepted", tc.alias, tc.claim)
			}

			// The token endpoint does not need sub.
			if rec := f.exchange(sign("https://oauth2.googleapis.com/token")); tc.claim != "sub" && rec.Code != http.StatusBadRequest {
				t.Errorf("assertion with %s instead of %s = %d, want 400", tc.alias, tc.claim, rec.Code)
			}
		})
	}

	// The look-alike does not override the real claim either: exp is past, Exp is not.
	f := newFixture(t)
	now := f.clock.Now().Unix()

	jwt := f.sign("kid1", f.claims(func(c map[string]any) {
		c["aud"], c["iat"], c["exp"], c["Exp"], c["eXp"] = apiAud, now-60, now-1, now+3600, now+3600
	}))
	if _, ok := f.auth.Authenticate(context.Background(), emuHost, jwt); ok {
		t.Error("expired JWT accepted because of a look-alike exp claim")
	}
}

// heldTokens counts the tokens in the snapshot of m.
func heldTokens(t *testing.T, m *oauthprov.Mock) int {
	t.Helper()

	var state struct {
		Tokens map[string]json.RawMessage `json:"tokens"`
	}

	seg, err := snapshottest.Take(t.Context(), m, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	if err := json.Unmarshal(seg.State, &state); err != nil {
		t.Fatal(err)
	}

	return len(state.Tokens)
}
