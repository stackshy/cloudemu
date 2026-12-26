package gcp

import (
	"net/http"
	"path"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/authctx"
	"github.com/stackshy/cloudemu/v2/server/gcp/iam"
	"github.com/stackshy/cloudemu/v2/server/gcp/oauth"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

// Google's 401 messages, verbatim.
//
//nolint:gosec // G101: public error text, not credentials.
const (
	missingCredentialMsg = "Request is missing required authentication credential. " +
		"Expected OAuth 2 access token, login cookie or other valid authentication credential. " +
		"See https://developers.google.com/identity/sign-in/web/devconsole-project."
	invalidCredentialMsg = "Request had invalid authentication credentials. " +
		"Expected OAuth 2 access token, login cookie or other valid authentication credential. " +
		"See https://developers.google.com/identity/sign-in/web/devconsole-project."

	bearerPrefix = "bearer "

	// discoveryPrefix roots the Discovery API documents.
	discoveryPrefix = "/discovery/v1/apis"
)

type preDispatch = func(http.ResponseWriter, *http.Request) (*http.Request, bool)

// resolver is Server.Resolve: it finds the route and the handler that serve a
// request.
type resolver = func(*http.Request) (*http.Request, *server.Route, server.Handler)

// newAuthenticator resolves bearer tokens: the admin token, tokens issued by
// the token endpoint, and self-signed service-account JWTs checked against IAM.
func newAuthenticator(d *Drivers, tokens *oauth.Store, iamH *iam.Handler) *oauth.Authenticator {
	var dir oauth.Directory
	if iamH != nil {
		dir = iamH
	}

	return oauth.NewAuthenticator(tokens, dir, d.AdminToken, d.Clock)
}

// newAuthGate authenticates each request's bearer token and attaches the caller
// to the context, or writes Google's 401 with the codec of the route and stops
// dispatch. It only reads
// headers, so the request body is left for the downstream handler.
func newAuthGate(auth *oauth.Authenticator, resolve resolver) preDispatch {
	refuse := func(w http.ResponseWriter, r *http.Request, msg string) (*http.Request, bool) {
		var codec server.Codec = gcprest.OnePlatform
		if _, route, _ := resolve(r); route != nil && route.Codec != nil {
			codec = route.Codec
		}

		codec.WriteError(w, r, cerrors.New(cerrors.Unauthenticated, msg))

		return r, false
	}

	return func(w http.ResponseWriter, r *http.Request) (*http.Request, bool) {
		if authExempt(r) {
			return r, true
		}

		token, present := bearerToken(r)
		if !present {
			return refuse(w, r, missingCredentialMsg)
		}

		principal, ok := auth.Authenticate(r.Context(), token)
		if !ok {
			return refuse(w, r, invalidCredentialMsg)
		}

		return r.WithContext(authctx.WithGCPPrincipal(r.Context(), principal)), true
	}
}

// authExempt reports whether the request is served without credentials: a POST
// to the token endpoint (a caller cannot hold a token before it gets one), API
// discovery, a GET of service-account public keys and the /_cloudemu control
// plane (it has its own admin token). The path is matched both as sent and with
// a "/<api>.googleapis.com" alias stripped. GCS signed URLs are not exempt: the
// emulator does not verify their signatures, so exempting them would let any
// request through.
func authExempt(r *http.Request) bool {
	if exemptPath(r.Method, r.URL.Path) {
		return true
	}

	rewritten := NormalizeAlias(r)

	return rewritten.URL.Path != r.URL.Path && exemptPath(r.Method, rewritten.URL.Path)
}

func exemptPath(method, p string) bool {
	// A non-canonical path ("/a/../b", "//x") is never exempt.
	if path.Clean(p) != p {
		return false
	}

	if oauth.IsTokenPath(p) {
		return method == http.MethodPost
	}

	if iam.IsPublicKeyPath(p) {
		return method == http.MethodGet
	}

	return p == "/$discovery/rest" ||
		p == discoveryPrefix || strings.HasPrefix(p, discoveryPrefix+"/") ||
		strings.HasPrefix(p, "/_cloudemu/")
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
