package aad

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/oauth2"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// Token endpoint path suffixes. azurerm/go-azure-sdk uses the v2 (MSAL) form;
// the v1 (ADAL) form is accepted too so other tools/SDKs still resolve.
const (
	tokenSuffixV2 = "/oauth2/v2.0/token" //nolint:gosec // G101 false positive: an OAuth2 URL path suffix, not a credential
	tokenSuffixV1 = "/oauth2/token"      //nolint:gosec // G101 false positive: an OAuth2 URL path suffix, not a credential
)

// maxFormBytes bounds the token-request body read, so a client cannot exhaust
// memory through the form parser. A client-credentials form is a few hundred
// bytes; 64 KiB is generous headroom.
const maxFormBytes = 64 << 10

// TokenHandler serves the OAuth2 client-credentials token endpoint. CloudEmu
// accepts any credentials, so it neither reads the client secret nor verifies
// anything; the provider mints the token on its clock.
type TokenHandler struct {
	tenantID string
	tokens   iamdriver.AzureTokens
}

// NewToken returns a token handler that issues through tokens. tenantID is the
// fallback tenant used in the issued claims when the request path carries
// none.
func NewToken(tenantID string, tokens iamdriver.AzureTokens) *TokenHandler {
	return &TokenHandler{tenantID: tenantID, tokens: tokens}
}

// claims accepts POST requests to an OAuth2 token path.
func (*TokenHandler) claims(r *http.Request) bool {
	return r.Method == http.MethodPost && isTokenPath(r.URL.Path)
}

// Routes declares the token endpoints at any tenant path.
func (h *TokenHandler) Routes() []server.Route {
	post := []string{http.MethodPost}

	return server.WithCodec(oauth2.Codec{}, []server.Route{
		{Service: entraService, Match: server.Match{Template: "/**" + tokenSuffixV2, Methods: post}, Owns: h.claims, Public: server.Always},
		{Service: entraService, Match: server.Match{Template: "/**" + tokenSuffixV1, Methods: post}, Owns: h.claims, Public: server.Always},
	})
}

// supportedGrantTypes lists the OAuth2 grant types the emulator accepts on
// the token endpoint; an omitted grant_type stays accepted for compatibility.
var supportedGrantTypes = map[string]bool{
	"client_credentials": true,
	"authorization_code": true,
	"refresh_token":      true,
	"password":           true,
	"urn:ietf:params:oauth:grant-type:jwt-bearer":  true,
	"urn:ietf:params:oauth:grant-type:device_code": true,
}

// ServeHTTP issues the bearer-token response.
func (h *TokenHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	grant := iamdriver.AzureTokenGrant{Tenant: h.tenantForRequest(r), Audience: baseURL(r) + "/"}

	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	}

	if err := r.ParseForm(); err != nil {
		oauth2.WriteError(w, oauth2.InvalidRequest, "The request body is malformed or too large.")

		return
	}

	if gt := r.PostFormValue("grant_type"); gt != "" && !supportedGrantTypes[gt] {
		oauth2.WriteError(w, oauth2.UnsupportedGrantType, "The provided grant_type is not supported.")

		return
	}

	grant.AppID = r.PostFormValue("client_id")

	if aud := requestedAudience(r.PostFormValue("scope"), r.PostFormValue("resource")); aud != "" {
		grant.Audience = aud
	}

	issued := h.tokens.IssueToken(grant)
	lifetime := int(issued.Lifetime.Seconds())

	writeJSON(w, http.StatusOK, tokenResponse{
		TokenType:    "Bearer",
		ExpiresIn:    lifetime,
		ExtExpiresIn: lifetime,
		AccessToken:  issued.Token,
	})
}

// requestedAudience returns the aud claim Entra issues for a token request: the
// resource of a v1 request, or the resource part of the first v2 scope that is
// not an OpenID scope (https://storage.azure.com/.default gives
// https://storage.azure.com). It returns "" when the request names neither, and
// the caller then uses the emulator's own address.
func requestedAudience(scope, resource string) string {
	if resource = strings.TrimSpace(resource); resource != "" {
		return resource
	}

	for _, s := range strings.Fields(scope) {
		switch s {
		case "openid", "profile", "email", "offline_access":
			continue
		}

		// A v2 scope is {resource}/{permission}, for example /.default or
		// /user_impersonation; the resource is everything before the last slash
		// after the scheme.
		if i := strings.LastIndex(s, "/"); i > strings.Index(s, "://")+2 {
			return s[:i]
		}

		return s
	}

	return ""
}

// tenantForRequest returns the tenant GUID from the request path
// (/{tenant}/oauth2/...), falling back to the handler's configured tenant.
func (h *TokenHandler) tenantForRequest(r *http.Request) string {
	prefix := strings.TrimSuffix(strings.TrimSuffix(r.URL.Path, tokenSuffixV2), tokenSuffixV1)
	prefix = strings.Trim(prefix, "/")

	// The tenant is the last remaining path segment before the oauth2 suffix.
	if i := strings.LastIndex(prefix, "/"); i >= 0 {
		prefix = prefix[i+1:]
	}

	if prefix == "" {
		return h.tenantID
	}

	return prefix
}

// isTokenPath reports whether p is an OAuth2 token endpoint path.
func isTokenPath(p string) bool {
	return strings.HasSuffix(p, tokenSuffixV2) || strings.HasSuffix(p, tokenSuffixV1)
}

// tokenResponse is the OAuth2 token endpoint's JSON body.
type tokenResponse struct {
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	ExtExpiresIn int    `json:"ext_expires_in"`
	AccessToken  string `json:"access_token"`
}
