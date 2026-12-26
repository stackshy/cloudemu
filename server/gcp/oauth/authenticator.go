package oauth

import (
	"context"
	"crypto/subtle"
	"errors"
	"strings"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/server/authctx"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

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
// unknown, expired, or no longer backed by a live key.
func (a *Authenticator) Authenticate(ctx context.Context, token string) (authctx.GCPPrincipal, bool) {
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
		if email, ok := a.selfSignedJWT(ctx, token); ok {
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
func (a *Authenticator) selfSignedJWT(ctx context.Context, token string) (string, bool) {
	if a.dir == nil {
		return "", false
	}

	j, err := parseJWT(token)
	if err != nil || j.claims.Iss == "" || j.claims.Sub != j.claims.Iss {
		return "", false
	}

	if j.claims.Exp <= 0 || !a.clock.Now().Before(unixTime(j.claims.Exp)) {
		return "", false
	}

	keys, err := a.dir.VerificationKeys(ctx, j.claims.Iss, j.header.Kid)
	if err != nil || !j.verify(keys) {
		return "", false
	}

	return j.claims.Iss, true
}
