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
	"github.com/stackshy/cloudemu/v2/server/authctx"
	"github.com/stackshy/cloudemu/v2/server/gcp/oauth"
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

// ValidateScopes knows one scope.
func (f *fakeDir) ValidateScopes(scopes string) error {
	if scopes != cloudScope {
		return cerrors.New(cerrors.InvalidArgument, "bad scope")
	}

	return nil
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
	dir   *fakeDir
	key   *rsa.PrivateKey
	clock *config.FakeClock
	store *oauth.Store
	auth  *oauth.Authenticator
	srv   http.Handler
}

func newFixture(t *testing.T) *fixture {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, rsaBits)
	if err != nil {
		t.Fatal(err)
	}

	clock := config.NewFakeClock(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	dir := &fakeDir{keys: map[string]*rsa.PublicKey{"kid1": &key.PublicKey}, keyOff: map[string]bool{}}
	store := oauth.NewStore(clock)

	return &fixture{
		dir: dir, key: key, clock: clock, store: store,
		auth: oauth.NewAuthenticator(store, dir, "admintok", clock),
		srv:  oauth.NewHandler(store, dir, clock),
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

	kept, _, err := f.store.Issue("other@proj.iam.gserviceaccount.com", time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	f.dir.afterLookup = func() {
		f.dir.mu.Lock()
		delete(f.dir.keys, "kid1")
		f.dir.mu.Unlock()
		f.store.Revoke(saEmail)
	}

	rec := f.exchange(f.sign("kid1", f.claims(nil)))
	if code, _ := errCode(t, rec); rec.Code != http.StatusBadRequest || code != "invalid_grant" {
		t.Fatalf("exchange with a dropped key = %d %s, want 400 invalid_grant", rec.Code, code)
	}

	if _, ok := f.store.Lookup(kept); !ok || f.store.Len() != 1 {
		t.Fatalf("store holds %d tokens (other account's kept: %v), want only the other account's", f.store.Len(), ok)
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
	h := oauth.NewHandler(f.store, f.dir, f.clock)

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
		if got := h.Matches(httptest.NewRequest(tc.method, tc.path, nil)); got != tc.want {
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

	noAdmin := oauth.NewAuthenticator(f.store, f.dir, "", f.clock)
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

func TestStoreExpiryAndBound(t *testing.T) {
	clock := config.NewFakeClock(time.Unix(1_700_000_000, 0))
	s := oauth.NewStore(clock)

	tok, _, err := s.Issue("a@b.c", time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	if email, ok := s.Lookup(tok); !ok || email != "a@b.c" {
		t.Fatalf("lookup: %q %v", email, ok)
	}

	clock.Advance(2 * time.Minute)

	if _, ok := s.Lookup(tok); ok {
		t.Fatal("expired token found")
	}

	if s.Len() != 0 {
		t.Fatalf("expired token not pruned: %d", s.Len())
	}

	for i := 0; i < 10050; i++ {
		if _, _, err := s.Issue("a@b.c", time.Hour); err != nil {
			t.Fatal(err)
		}
	}

	if s.Len() > 10000 {
		t.Fatalf("store grew past its bound: %d", s.Len())
	}
}

func TestStoreRevokeDropsOnlyThatAccount(t *testing.T) {
	s := oauth.NewStore(nil)
	a1, _, _ := s.Issue("a@x", time.Hour)
	a2, _, _ := s.Issue("a@x", time.Hour)
	b, _, _ := s.Issue("b@x", time.Hour)

	s.Revoke("a@x")

	for _, tok := range []string{a1, a2} {
		if _, ok := s.Lookup(tok); ok {
			t.Error("revoked token still valid")
		}
	}

	if email, ok := s.Lookup(b); !ok || email != "b@x" {
		t.Errorf("other account's token = %q %v", email, ok)
	}
}

func TestStoreConcurrent(t *testing.T) {
	clock := config.NewFakeClock(time.Unix(1_700_000_000, 0))
	s := oauth.NewStore(clock)

	var wg sync.WaitGroup

	for g := 0; g < 8; g++ {
		wg.Add(1)

		go func() {
			defer wg.Done()

			for i := 0; i < 200; i++ {
				tok, _, err := s.Issue("a@b.c", time.Duration(i%5+1)*time.Second)
				if err != nil {
					t.Error(err)
					return
				}

				s.Lookup(tok)
				s.Lookup("ya29.c.nope")
				clock.Advance(100 * time.Millisecond)
			}
		}()
	}

	wg.Wait()
}
