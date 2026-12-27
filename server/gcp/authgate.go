package gcp

import (
	"encoding/json"
	"net/http"
	"path"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/authctx"
	"github.com/stackshy/cloudemu/v2/server/gcp/gcs"
	"github.com/stackshy/cloudemu/v2/server/gcp/iam"
	"github.com/stackshy/cloudemu/v2/server/gcp/oauth"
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
	storageMissingCredentialMsg = "Login Required"
	storageInvalidCredentialMsg = "Invalid Credentials"
	storageErrorDomain          = "global"

	bearerChallenge = `Bearer realm="https://accounts.google.com/"`

	bearerPrefix = "bearer "

	// accessTokenParam is the query parameter that carries an access token in
	// place of the Authorization header.
	accessTokenParam = "access_token"

	// discoveryPrefix roots the Discovery API documents.
	discoveryPrefix = "/discovery/v1/apis"
)

type preDispatch = func(http.ResponseWriter, *http.Request) (*http.Request, bool)

// newPreDispatch builds the single pre-dispatch hook: the opt-in auth gate (only
// under EnforceAuth, so the default request path is unchanged) followed by the
// shared-path alias rewrite.
func newPreDispatch(d *Drivers, tokens *oauth.Store, iamH *iam.Handler) preDispatch {
	if !d.EnforceAuth {
		return sharedpath.Rewrite
	}

	gate := newAuthGate(newAuthenticator(d, tokens, iamH))

	return func(w http.ResponseWriter, r *http.Request) (*http.Request, bool) {
		r, ok := gate(w, r)
		if !ok {
			return r, false
		}

		return sharedpath.Rewrite(w, r)
	}
}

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
// to the context, or writes Google's 401 and stops dispatch. It only reads
// headers and the URL, so the request body is left for the downstream handler.
func newAuthGate(auth *oauth.Authenticator) preDispatch {
	return func(w http.ResponseWriter, r *http.Request) (*http.Request, bool) {
		if authExempt(w, r) {
			return r, true
		}

		token, present := callerToken(r)
		if !present {
			writeMissingCredential(w, r)
			return r, false
		}

		principal, ok := auth.Authenticate(r.Context(), r.Host, token)
		if !ok {
			writeInvalidCredential(w, r)
			return r, false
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
func authExempt(w http.ResponseWriter, r *http.Request) bool {
	if exemptPath(r.Method, r.URL.Path) {
		return true
	}

	rewritten, _ := sharedpath.Rewrite(w, r)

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

// writeMissingCredential answers a request that carries no credential.
func writeMissingCredential(w http.ResponseWriter, r *http.Request) {
	if isStorageJSONRequest(w, r) {
		writeStorageUnauthenticated(w, "required", storageMissingCredentialMsg)
		return
	}

	writeUnauthenticated(w, missingCredentialMsg)
}

// writeInvalidCredential answers a request whose credential is not accepted.
func writeInvalidCredential(w http.ResponseWriter, r *http.Request) {
	if isStorageJSONRequest(w, r) {
		writeStorageUnauthenticated(w, "authError", storageInvalidCredentialMsg)
		return
	}

	writeUnauthenticated(w, invalidCredentialMsg)
}

// isStorageJSONRequest reports whether the request calls the Cloud Storage JSON
// API, as sent or with a "/<api>.googleapis.com" alias stripped.
func isStorageJSONRequest(w http.ResponseWriter, r *http.Request) bool {
	rewritten, _ := sharedpath.Rewrite(w, r)

	return gcs.IsJSONAPIPath(rewritten.URL.Path)
}

func writeUnauthenticated(w http.ResponseWriter, msg string) {
	writeUnauthorizedBody(w, map[string]any{
		keyCode: http.StatusUnauthorized, keyMessage: msg, "status": "UNAUTHENTICATED",
	})
}

// writeStorageUnauthenticated writes the 401 of the Cloud Storage JSON API,
// whose clients read the reason from errors[].
// https://cloud.google.com/storage/docs/json_api/v1/status-codes#401-unauthorized
func writeStorageUnauthenticated(w http.ResponseWriter, reason, msg string) {
	writeUnauthorizedBody(w, map[string]any{
		keyCode: http.StatusUnauthorized, keyMessage: msg,
		"errors": []map[string]string{{
			"domain": storageErrorDomain, "reason": reason, keyMessage: msg,
			"locationType": "header", "location": "Authorization",
		}},
	})
}

func writeUnauthorizedBody(w http.ResponseWriter, body map[string]any) {
	w.Header().Set("WWW-Authenticate", bearerChallenge)
	w.Header().Set("Content-Type", "application/json; charset=UTF-8")
	w.WriteHeader(http.StatusUnauthorized)

	_ = json.NewEncoder(w).Encode(map[string]any{"error": body})
}
