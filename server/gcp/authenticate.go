package gcp

import (
	"context"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/authctx"
	"github.com/stackshy/cloudemu/v2/server/gcp/iam"
	"github.com/stackshy/cloudemu/v2/server/gcp/oauth"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

// Google's 401 messages, verbatim.
const (
	missingCredentialMsg = "Request is missing required authentication credential. " +
		"Expected OAuth 2 access token, login cookie or other valid authentication credential. " +
		"See https://developers.google.com/identity/sign-in/web/devconsole-project."
	invalidCredentialMsg = "Request had invalid authentication credentials. " +
		"Expected OAuth 2 access token, login cookie or other valid authentication credential. " +
		"See https://developers.google.com/identity/sign-in/web/devconsole-project."

	bearerPrefix = "bearer "
	// accessTokenParam is the query parameter that carries an access token in
	// place of the Authorization header.
	accessTokenParam = "access_token"
)

// newAuthenticator resolves bearer tokens: the admin token, access tokens the
// provider issued, and self-signed service-account JWTs checked against IAM.
func newAuthenticator(d *Drivers, iamH *iam.Handler) *oauth.Authenticator {
	var dir oauth.Directory
	if iamH != nil {
		dir = iamH
	}

	return oauth.NewAuthenticator(d.OAuth, dir, d.AdminToken, d.Clock)
}

// bearerAuthenticator checks Google OAuth bearer tokens. It only reads
// headers and the URL, so the request body is left for the handler.
type bearerAuthenticator struct{ auth *oauth.Authenticator }

func newBearerAuthenticator(auth *oauth.Authenticator) bearerAuthenticator {
	return bearerAuthenticator{auth: auth}
}

// Scope implements server.Authenticator: an access token carries no limits of
// its own the emulator checks.
func (bearerAuthenticator) Scope(*http.Request, *server.Call) error { return nil }

// Authenticate implements server.Authenticator.
func (a bearerAuthenticator) Authenticate(r *http.Request, _ *server.Call) (context.Context, error) {
	if isPublicPath(r.Method, r.URL.Path) {
		return r.Context(), nil
	}

	token, present := callerToken(r)
	if !present {
		return nil, cerrors.NewReason(cerrors.Unauthenticated, gcprest.ReasonAuthRequired, missingCredentialMsg)
	}

	principal, ok := a.auth.Authenticate(r.Context(), r.Host, token)
	if !ok {
		return nil, cerrors.New(cerrors.Unauthenticated, invalidCredentialMsg)
	}

	return authctx.WithCaller(authctx.WithGCPPrincipal(r.Context(), principal), callerOf(principal)), nil
}

// callerOf is the caller behind a principal. The admin token is no account of
// the project, so its caller has only a kind.
func callerOf(p authctx.GCPPrincipal) authctx.Caller {
	if p.Kind == authctx.GCPAdmin {
		return authctx.Caller{Cloud: cloudName, Kind: authctx.KindUser}
	}

	return authctx.Caller{Cloud: cloudName, Kind: authctx.KindServiceAccount, ID: p.Email, Display: p.Email}
}

// callerToken returns the access token of the request: the bearer token of the
// Authorization header, else the access_token query parameter.
// https://developers.google.com/identity/protocols/oauth2/service-account#callinganapi
func callerToken(r *http.Request) (string, bool) {
	if t, ok := bearerToken(r); ok {
		return t, true
	}

	t := r.URL.Query().Get(accessTokenParam)

	return t, t != ""
}

// bearerToken returns the token of an "Authorization: Bearer <t>" header.
func bearerToken(r *http.Request) (string, bool) {
	h := r.Header.Get("Authorization")
	if len(h) < len(bearerPrefix) || !strings.EqualFold(h[:len(bearerPrefix)], bearerPrefix) {
		return "", false
	}

	t := strings.TrimSpace(h[len(bearerPrefix):])

	return t, t != ""
}
