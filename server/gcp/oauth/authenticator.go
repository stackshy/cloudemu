package oauth

import (
	"context"
	"crypto/subtle"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/server/authctx"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// googleAPIsSuffix ends the host of every Google API endpoint.
const googleAPIsSuffix = ".googleapis.com"

// Authenticator resolves a bearer token to a caller: the serve admin token, an
// access token the emulator issued, or a self-signed service-account JWT.
type Authenticator struct {
	tokens     iamdriver.AccessTokens
	dir        Directory
	adminToken string
	clock      config.Clock
}

// NewAuthenticator builds an Authenticator. tokens may be nil (no issued token
// is accepted), adminToken may be empty (no admin bootstrap identity) and dir
// may be nil (self-signed JWTs are then refused). clock checks JWT expiry.
func NewAuthenticator(tokens iamdriver.AccessTokens, dir Directory, adminToken string, clock config.Clock) *Authenticator {
	return &Authenticator{tokens: tokens, dir: dir, adminToken: adminToken, clock: clock}
}

// Authenticate reports the caller behind token, or ok=false when the token is
// unknown, expired, or no longer backed by a live key. host is the Host of the
// request, which a self-signed JWT may name as its audience.
func (a *Authenticator) Authenticate(ctx context.Context, host, token string) (authctx.GCPPrincipal, bool) {
	if a.adminToken != "" && subtle.ConstantTimeCompare([]byte(token), []byte(a.adminToken)) == 1 {
		return authctx.GCPPrincipal{Kind: authctx.GCPAdmin}, true
	}

	if t := a.issuedToken(ctx, token); t != nil {
		if !a.accountLive(ctx, t.Email) {
			return authctx.GCPPrincipal{}, false
		}

		return authctx.GCPPrincipal{Kind: authctx.GCPServiceAccount, Email: t.Email}, true
	}

	if strings.Count(token, ".") == jwtParts-1 {
		if email, ok := a.selfSignedJWT(ctx, host, token); ok {
			return authctx.GCPPrincipal{Kind: authctx.GCPServiceAccount, Email: email}, true
		}
	}

	return authctx.GCPPrincipal{}, false
}

// issuedToken returns the live access token the emulator issued, or nil.
func (a *Authenticator) issuedToken(ctx context.Context, token string) *iamdriver.AccessToken {
	if a.tokens == nil {
		return nil
	}

	t, err := a.tokens.AccessToken(ctx, token)
	if err != nil {
		return nil
	}

	return t
}

// accountLive reports whether an issued token's service account still exists
// and is enabled, so deleting or disabling the account stops its tokens at once.
// Having no usable key is fine: a token from generateAccessToken needs none.
func (a *Authenticator) accountLive(ctx context.Context, email string) bool {
	if a.dir == nil {
		return true
	}

	_, err := a.dir.VerificationKeys(ctx, email, "")

	return !errors.Is(err, ErrAccountNotFound) && !errors.Is(err, ErrAccountDisabled)
}

// selfSignedJWT accepts a JWT a client signed itself with a service-account key
// and sent directly as the bearer (a "JWT access token"). The key and account
// are looked up on every call, so a token stops working the moment its key or
// account is disabled or deleted.
// https://developers.google.com/identity/protocols/oauth2/service-account#jwt-auth
func (a *Authenticator) selfSignedJWT(ctx context.Context, host, token string) (string, bool) {
	if a.dir == nil {
		return "", false
	}

	j, err := parseJWT(token)
	if err != nil || j.claims.Iss == "" || j.claims.Sub != j.claims.Iss {
		return "", false
	}

	if !namesAPI(&j.claims, host) || !a.lifetimeValid(&j.claims) {
		return "", false
	}

	keys, err := a.dir.VerificationKeys(ctx, j.claims.Iss, j.header.Kid)
	if err != nil || !j.verify(keys) {
		return "", false
	}

	return j.claims.Iss, true
}

// namesAPI reports whether the JWT is meant for an API: its audience is an API
// endpoint, or it has no audience and names a scope instead
// (https://google.aip.dev/auth/4111).
func namesAPI(c *Claims, host string) bool {
	if c.Aud == "" {
		return strings.TrimSpace(c.Scope) != ""
	}

	return apiAudience(c.Aud, host)
}

// apiAudience reports whether aud is the endpoint of a Google API
// ("https://SERVICE.googleapis.com/", with or without a path) or the
// emulator's own address. All APIs share one address here, so any service is
// accepted. The token endpoint is no API: a JWT for it is an assertion, not a
// bearer token.
func apiAudience(aud, host string) bool {
	if acceptedAudience(aud, host) {
		return false
	}

	u, err := url.Parse(aud)
	if err != nil || u.Host == "" {
		return false
	}

	return strings.EqualFold(u.Host, host) ||
		(u.Scheme == schemeHTTPS && strings.HasSuffix(strings.ToLower(u.Hostname()), googleAPIsSuffix))
}

// lifetimeValid applies the iat and exp rules: issued no later than now (give
// or take the clock skew), not expired, and at most an hour apart.
func (a *Authenticator) lifetimeValid(c *Claims) bool {
	if c.Iat <= 0 || c.Exp <= c.Iat || c.Exp-c.Iat > int64(maxAssertionLifetime/time.Second) {
		return false
	}

	now := a.clock.Now()

	return !unixTime(c.Iat).After(now.Add(clockSkew)) && now.Before(unixTime(c.Exp))
}
