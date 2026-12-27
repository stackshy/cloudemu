package kubernetes

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/stackshy/cloudemu/v2/server/wire/k8sstatus"
	"github.com/stackshy/cloudemu/v2/server/wire/oauth2"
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
// A real cluster serves this from a dedicated oauth-openshift.apps.* host. The
// emulator serves it inline under the cluster's own URL. The provider checks the
// password, with or without --enforce-auth.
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
// no or wrong credentials it issues a Basic challenge; with right ones it mints a token
// and 302-redirects with the token in the fragment (response_type=token) or a
// code in the query (response_type=code).
func (h *Handler) serveOAuthAuthorize(w http.ResponseWriter, r *http.Request, uid, absBase string) {
	user, password, present := r.BasicAuth()
	if !present {
		challengeOAuth(w)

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

	token, ok := h.api.Login(uid, user, password)
	if !ok {
		challengeOAuth(w)

		return
	}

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

// challengeOAuth refuses a login without credentials or with wrong ones: oc asks
// for them and tries again.
func challengeOAuth(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Basic realm="openshift"`)
	k8sstatus.WriteStatus(w, http.StatusUnauthorized, metav1.StatusReasonUnauthorized, "Unauthorized")
}

// redirectWithCode 302-redirects an authorization-code response to the
// server-constructed target (already validated by the caller). The emulator
// reuses the minted token as the code, and the token endpoint hands it back.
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

// serveOAuthToken implements the token endpoint, for the authorization_code grant
// of oc's PKCE flow. The request's Basic auth is the CLIENT
// (openshift-challenging-client), not the user: the user identity rides on the
// `code`, which redirectWithCode set to a user-bound token minted at authorize.
// So the code is looked up to recover the user and returned as the access token.
func (h *Handler) serveOAuthToken(w http.ResponseWriter, r *http.Request, uid string) {
	// The endpoint is unauthenticated, so cap the urlencoded body before
	// ParseForm buffers it.
	r.Body = http.MaxBytesReader(w, r.Body, maxOAuthBodyBytes)
	if err := r.ParseForm(); err != nil {
		oauth2.WriteError(w, oauth2.InvalidRequest, "malformed or oversized token request body")

		return
	}

	code, grant := r.Form.Get("code"), r.Form.Get("grant_type")

	switch {
	case grant == "":
		oauth2.WriteError(w, oauth2.InvalidRequest, "the grant_type parameter is required")
	case grant != grantAuthorizationCode:
		oauth2.WriteError(w, oauth2.UnsupportedGrantType, "the authorization grant type is not supported by the authorization server")
	case code == "":
		oauth2.WriteError(w, oauth2.InvalidRequest, "the code parameter is required")
	case h.api.OAuthTokenUser(uid, code) == "":
		// The code is the user-bound token the authorize step issued. One the
		// server never issued is invalid_grant, as in real OAuth.
		oauth2.WriteError(w, oauth2.InvalidGrant, "the authorization code is invalid or expired")
	default:
		k8sstatus.WriteJSON(w, http.StatusOK, &oauthToken{
			AccessToken: code, ExpiresIn: oauthTokenExpiresIn, Scope: oauthTokenScope, TokenType: oauthTokenType,
		})
	}
}
