package gcp

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/authctx"
	"github.com/stackshy/cloudemu/v2/server/gcp/gcpauth"
	"github.com/stackshy/cloudemu/v2/server/gcp/iam"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
)

// Google's 401 bodies and challenge, verbatim.
//
//nolint:gosec // G101: public error text and challenge header, not credentials.
const (
	missingCredentialMsg = "Request is missing required authentication credential. " +
		"Expected OAuth 2 access token, login cookie or other valid authentication credential. " +
		"See https://developers.google.com/identity/sign-in/web/devconsole-project."
	invalidCredentialMsg = "Request had invalid authentication credentials. " +
		"Expected OAuth 2 access token, login cookie or other valid authentication credential. " +
		"See https://developers.google.com/identity/sign-in/web/devconsole-project."
	bearerChallenge = `Bearer realm="https://accounts.google.com/"`

	bearerPrefix = "bearer "
)

type preDispatch = func(http.ResponseWriter, *http.Request) (*http.Request, bool)

// newPreDispatch builds the single pre-dispatch hook: the opt-in auth gate (only
// under EnforceAuth, so the default request path is unchanged) followed by the
// shared-path alias rewrite.
func newPreDispatch(d *Drivers, tokens *gcpauth.Store, iamH *iam.Handler) preDispatch {
	if !d.EnforceAuth {
		return sharedpath.Rewrite
	}

	var dir gcpauth.Directory
	if iamH != nil {
		dir = iamH
	}

	gate := newAuthGate(gcpauth.NewAuthenticator(tokens, dir, d.AdminToken, d.Clock))

	return func(w http.ResponseWriter, r *http.Request) (*http.Request, bool) {
		r, ok := gate(w, r)
		if !ok {
			return r, false
		}

		return sharedpath.Rewrite(w, r)
	}
}

// newAuthGate authenticates each request's bearer token and attaches the caller
// to the context, or writes Google's 401 and stops dispatch. It only reads
// headers, so the request body is left for the downstream handler.
func newAuthGate(auth *gcpauth.Authenticator) preDispatch {
	return func(w http.ResponseWriter, r *http.Request) (*http.Request, bool) {
		if authExempt(w, r) {
			return r, true
		}

		token, present := bearerToken(r)
		if !present {
			writeUnauthenticated(w, missingCredentialMsg)
			return r, false
		}

		principal, ok := auth.Authenticate(r.Context(), token)
		if !ok {
			writeUnauthenticated(w, invalidCredentialMsg)
			return r, false
		}

		return r.WithContext(authctx.WithGCPPrincipal(r.Context(), principal)), true
	}
}

// authExempt reports whether the request is served without credentials: the
// token endpoint (a caller cannot hold a token before it gets one), API
// discovery, GCS signed URLs (the signature is the credential) and the
// /_cloudemu control plane (it has its own admin token). The path is matched
// both as sent and with a "/<api>.googleapis.com" alias stripped.
func authExempt(w http.ResponseWriter, r *http.Request) bool {
	if exemptPath(r.URL.Path) || signedURL(r) {
		return true
	}

	rewritten, _ := sharedpath.Rewrite(w, r)

	return rewritten.URL.Path != r.URL.Path && exemptPath(rewritten.URL.Path)
}

func exemptPath(p string) bool {
	return gcpauth.IsTokenPath(p) ||
		strings.HasPrefix(p, "/$discovery/rest") ||
		strings.HasPrefix(p, "/discovery/v1/apis") ||
		strings.HasPrefix(p, "/_cloudemu/")
}

// signedURL reports a GCS V4 or V2 signed-URL request.
func signedURL(r *http.Request) bool {
	q := r.URL.Query()

	return q.Get("X-Goog-Signature") != "" || (q.Get("Signature") != "" && q.Get("GoogleAccessId") != "")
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

func writeUnauthenticated(w http.ResponseWriter, msg string) {
	w.Header().Set("WWW-Authenticate", bearerChallenge)
	w.Header().Set("Content-Type", "application/json; charset=UTF-8")
	w.WriteHeader(http.StatusUnauthorized)

	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{"code": http.StatusUnauthorized, "message": msg, "status": "UNAUTHENTICATED"},
	})
}
