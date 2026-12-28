package kubernetes

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	k8s "github.com/stackshy/cloudemu/v2/providers/kubernetes"
	"github.com/stackshy/cloudemu/v2/server/wire/k8sstatus"
)

// OpenShift OAuth server: the surface `oc login` drives.
//
// `oc login <server> -u <user> -p <pass>` runs a challenging-client flow:
//  1. GET <server>/.well-known/oauth-authorization-server for the endpoints.
//  2. GET the authorization_endpoint with response_type=token; when unauthenticated
//     the server challenges with WWW-Authenticate: Basic, oc retries with the
//     credentials, and the server 302-redirects with the token in the URL fragment.
//  3. oc extracts #access_token and writes it into the kubeconfig, then calls
//     GET users/~ (whoami) to confirm the identity.
//
// A real cluster serves this from a dedicated oauth-openshift.apps.* host and
// authenticates against a real identity provider. The emulator serves it inline
// under the cluster's own URL and accepts ANY credentials (it is an
// unauthenticated test backend): the point is that the wire flow completes so
// `oc login` works, not that access is actually gated.
const (
	oauthWellKnownPath = "/.well-known/oauth-authorization-server"
	oauthAuthorizePath = "/oauth/authorize"
	oauthTokenPath     = "/oauth/token" //nolint:gosec // endpoint path, not a credential.
	oauthImplicitPath  = "/oauth/token/implicit"
)

// isOAuthPath reports whether path (below the /k8s/<uid> prefix) targets the
// OpenShift OAuth server, which a client reaches before it holds a token.
func isOAuthPath(path string) bool {
	return path == oauthWellKnownPath || strings.HasPrefix(path, "/oauth/")
}

// serveOAuth dispatches the OAuth discovery / authorize / token endpoints of
// cluster uid. absBase is the cluster's absolute URL (scheme://host/k8s/<uid>):
// the OAuth metadata must advertise absolute endpoints.
func (h *Handler) serveOAuth(w http.ResponseWriter, r *http.Request, uid, absBase string) {
	switch r.URL.Path {
	case oauthWellKnownPath:
		serveOAuthMetadata(w, absBase)
	case oauthAuthorizePath:
		h.serveOAuthAuthorize(w, r, uid, absBase)
	case oauthTokenPath:
		h.serveOAuthToken(w, r, uid)
	default:
		k8sstatus.WriteNotFound(w, "openshift oauth: unrecognized path "+r.URL.Path)
	}
}

// oauthMetadata is the RFC 8414 authorization-server metadata, with the fields
// a live OCP cluster sends.
type oauthMetadata struct {
	AuthorizationEndpoint         string   `json:"authorization_endpoint"`
	CodeChallengeMethodsSupported []string `json:"code_challenge_methods_supported"`
	GrantTypesSupported           []string `json:"grant_types_supported"`
	Issuer                        string   `json:"issuer"`
	ResponseTypesSupported        []string `json:"response_types_supported"`
	ScopesSupported               []string `json:"scopes_supported"`
	TokenEndpoint                 string   `json:"token_endpoint"`
}

// oauthToken is the answer of the token endpoint.
type oauthToken struct {
	AccessToken string `json:"access_token"`
	ExpiresIn   int    `json:"expires_in"`
	Scope       string `json:"scope"`
	TokenType   string `json:"token_type"`
}

// oauthError is an RFC 6749 error answer.
type oauthError struct {
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

const (
	grantAuthorizationCode = "authorization_code"
	responseTypeCode       = "code"

	// What every minted token is.
	oauthTokenType      = "Bearer"
	oauthTokenScope     = "user:full"
	oauthTokenExpiresIn = 86400
)

// serveOAuthMetadata answers the authorization-server metadata.
func serveOAuthMetadata(w http.ResponseWriter, absBase string) {
	k8sstatus.WriteJSON(w, http.StatusOK, &oauthMetadata{
		AuthorizationEndpoint:         absBase + oauthAuthorizePath,
		CodeChallengeMethodsSupported: []string{"plain", "S256"},
		GrantTypesSupported:           []string{grantAuthorizationCode, "implicit"},
		Issuer:                        absBase,
		ResponseTypesSupported:        []string{responseTypeCode, "token"},
		ScopesSupported: []string{
			"user:check-access", oauthTokenScope, "user:info", "user:list-projects", "user:list-scoped-projects",
		},
		TokenEndpoint: absBase + oauthTokenPath,
	})
}

// serveOAuthAuthorize implements the challenging-client authorize endpoint. With
// no credentials it issues a Basic challenge; with credentials it mints a token
// and 302-redirects with the token in the fragment (response_type=token) or a
// code in the query (response_type=code).
func (h *Handler) serveOAuthAuthorize(w http.ResponseWriter, r *http.Request, uid, absBase string) {
	// The password is ignored: the emulator authenticates no one.
	user, _, ok := r.BasicAuth()
	if !ok || user == "" {
		// Challenge: oc retries the request with Authorization: Basic.
		w.Header().Set("WWW-Authenticate", `Basic realm="openshift"`)
		k8sstatus.WriteStatus(w, http.StatusUnauthorized, metav1.StatusReasonUnauthorized,
			"openshift oauth: authentication required")

		return
	}

	q := r.URL.Query()

	// Resolve the redirect target from the server's OWN OAuth endpoint, not from
	// the client-supplied string: an authorize endpoint that echoes an arbitrary
	// redirect_uri is an open redirect that leaks the access token (carried in the
	// fragment). The client's redirect_uri is only accepted when it matches the
	// cluster's implicit endpoint; the value emitted is always server-constructed.
	target, valid := allowedRedirectTarget(absBase, q.Get("redirect_uri"))
	if !valid {
		k8sstatus.WriteBadRequest(w, "openshift oauth: redirect_uri does not match the cluster OAuth endpoint")

		return
	}

	token := h.api.MintOAuthToken(uid, user)

	if q.Get("response_type") == responseTypeCode {
		redirectWithCode(w, r, target, q.Get("state"), token)

		return
	}

	// Default (response_type=token): the implicit flow oc login uses.
	frag := url.Values{
		"access_token": {token},
		"expires_in":   {strconv.Itoa(oauthTokenExpiresIn)},
		"scope":        {oauthTokenScope},
		"token_type":   {oauthTokenType},
	}
	if st := q.Get("state"); st != "" {
		frag.Set("state", st)
	}

	//nolint:gosec // G710: allowedRedirectTarget built the target, no client string is in it.
	http.Redirect(w, r, target+"#"+frag.Encode(), http.StatusFound)
}

// redirectWithCode 302-redirects an authorization-code response to the
// server-constructed target (already validated by the caller). The emulator
// reuses the minted token as the code (a real server exchanges the code at the
// token endpoint; here the token endpoint just re-mints, so either resolves).
func redirectWithCode(w http.ResponseWriter, r *http.Request, target, state, code string) {
	q := url.Values{"code": {code}}
	if state != "" {
		q.Set("state", state)
	}

	sep := "?"
	if strings.Contains(target, "?") {
		sep = "&"
	}

	//nolint:gosec // G710: allowedRedirectTarget built the target, no client string is in it.
	http.Redirect(w, r, target+sep+q.Encode(), http.StatusFound)
}

// allowedRedirectTarget resolves the OAuth redirect target from the server's own
// absolute base, the cluster's /oauth/token/implicit endpoint. An empty
// redirect_uri defaults to it; a supplied redirect_uri is accepted only when it
// exactly matches it (the challenging client always sends this). The returned
// value is ALWAYS the server-constructed URL, never the client string, so it
// cannot be an open redirect regardless of what the client sends.
func allowedRedirectTarget(absBase, redirectURI string) (string, bool) {
	expected := absBase + oauthImplicitPath
	if redirectURI == "" || redirectURI == expected {
		return expected, true
	}

	return "", false
}

// maxOAuthBodyBytes caps the token request body. A real token request is a few
// hundred bytes of form fields.
const maxOAuthBodyBytes = 1 << 20

// serveOAuthToken implements the token endpoint (authorization_code grant that
// oc's PKCE flow uses). The request's Basic auth is the CLIENT
// (openshift-challenging-client), not the user: the user identity rides on the
// `code`, which redirectWithCode set to a user-bound token minted at authorize.
// So the code is looked up to recover the user and returned as the access token.
// For an authorization_code grant a missing or unknown code is an error; other
// grant types fall back to minting a token for the default user.
func (h *Handler) serveOAuthToken(w http.ResponseWriter, r *http.Request, uid string) {
	// The endpoint is unauthenticated, so cap the urlencoded body before
	// ParseForm buffers it.
	r.Body = http.MaxBytesReader(w, r.Body, maxOAuthBodyBytes)
	if err := r.ParseForm(); err != nil {
		writeOAuthError(w, "invalid_request", "malformed or oversized token request body")

		return
	}

	code := r.Form.Get("code")

	token := code

	if r.Form.Get("grant_type") == grantAuthorizationCode {
		// The code is the user-bound token the authorize step issued. One the
		// server never issued is invalid_grant, as in real OAuth.
		switch {
		case code == "":
			writeOAuthError(w, "invalid_request", "the code parameter is required")

			return
		case h.api.OAuthTokenUser(uid, code) == "":
			writeOAuthError(w, "invalid_grant", "the authorization code is invalid or expired")

			return
		}
	} else if token == "" || h.api.OAuthTokenUser(uid, token) == "" {
		// Other grant types are not authenticated by an earlier step; keep the
		// emulator's open behavior and mint a token for the default user.
		token = h.api.MintOAuthToken(uid, k8s.OAuthDefaultUser)
	}

	k8sstatus.WriteJSON(w, http.StatusOK, &oauthToken{
		AccessToken: token, ExpiresIn: oauthTokenExpiresIn, Scope: oauthTokenScope, TokenType: oauthTokenType,
	})
}

func writeOAuthError(w http.ResponseWriter, code, description string) {
	k8sstatus.WriteJSON(w, http.StatusBadRequest, &oauthError{Error: code, ErrorDescription: description})
}
