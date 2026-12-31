package acr

import (
	"fmt"
	"net/http"
	"net/url"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/authctx"
	"github.com/stackshy/cloudemu/v2/server/wire/oauth2"
	crdriver "github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
)

// The registry data plane uses challenge-based bearer auth: a request without a
// token gets a 401 with a WWW-Authenticate challenge, the client exchanges an
// Entra token for an ACR refresh token at POST /oauth2/exchange, then that one
// for an access token at POST /oauth2/token, and sends the request again.
//
// azcontainerregistry's Client sends its first call without the body and the
// whole call only after a 401. So the authenticate stage answers the challenge
// with authentication off too, or the body of a first PATCH would be lost.
const (
	oauthExchangePath = "/oauth2/exchange"
	oauthTokenPath    = "/oauth2/token" //nolint:gosec // not a credential: a URL path, flagged only because it contains "token"

	// maxOAuthFormBytes bounds the body of the two token endpoints, generously
	// larger than any real token form.
	maxOAuthFormBytes = 64 * 1024
)

// AuthScheme is how the callers of the registry data plane sign in.
const AuthScheme server.AuthScheme = "azure-registry"

// TokenRequest is a call to one of the two token endpoints.
type TokenRequest struct {
	// Exchange is true for an Entra token given for a refresh token, false for
	// a refresh token given for an access token.
	Exchange bool
	// Token is the token the caller gives.
	Token string
}

// ParseTokenRequest reads r when it is a call to a token endpoint of the
// registry. The body stays readable for the handler.
func ParseTokenRequest(r *http.Request) (t TokenRequest, ok bool) {
	switch r.URL.Path {
	case oauthExchangePath:
		return TokenRequest{Exchange: true, Token: tokenForm(r).Get("access_token")}, true
	case oauthTokenPath:
		return TokenRequest{Token: tokenForm(r).Get("refresh_token")}, true
	}

	return t, false
}

// tokenForm is the form body of r, empty when it is too large or malformed.
func tokenForm(r *http.Request) url.Values {
	body, err := server.PeekBody(r, maxOAuthFormBytes)
	if err != nil {
		return nil
	}

	form, err := url.ParseQuery(string(body))
	if err != nil {
		return nil
	}

	return form
}

// challengeFor returns the challenge for repo, or for the catalog when repo is
// empty, in the header shape authentication_policy.go's findServiceAndScope
// parses: comma-separated key="value" pairs directly after "Bearer ", no spaces.
func challengeFor(repo string) string {
	scope := "registry:catalog:*"
	if repo != "" {
		scope = fmt.Sprintf("repository:%s:*", repo)
	}

	return fmt.Sprintf(`Bearer realm="https://%s/oauth2/token",service=%q,scope=%q`,
		registryLoginServer, registryLoginServer, scope)
}

// serveOAuthExchange serves POST /oauth2/exchange: an Entra token for a refresh
// token of the same caller. Without --enforce-auth any token is taken.
func (h *Handler) serveOAuthExchange(w http.ResponseWriter, r *http.Request) {
	if !validTokenForm(w, r) {
		return
	}

	p, _ := authctx.AzurePrincipalFrom(r.Context())
	holder := crdriver.AzureTokenHolder{ObjectID: p.ObjectID, AppID: p.AppID, TenantID: p.TenantID}

	h.answerToken(w, "refresh_token", func(t crdriver.AzureRegistryTokens) (string, error) {
		return t.IssueRefreshToken(r.Context(), holder)
	})
}

// serveOAuthToken serves POST /oauth2/token: a refresh token for an access token
// of the same caller. Without --enforce-auth any token is taken.
func (h *Handler) serveOAuthToken(w http.ResponseWriter, r *http.Request) {
	if !validTokenForm(w, r) {
		return
	}

	h.answerToken(w, "access_token", func(t crdriver.AzureRegistryTokens) (string, error) {
		// An unknown token has no holder; the authenticate stage refuses it.
		holder, _ := t.VerifyRefreshToken(r.Context(), r.PostFormValue("refresh_token"))

		return t.IssueAccessToken(r.Context(), holder)
	})
}

func validTokenForm(w http.ResponseWriter, r *http.Request) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxOAuthFormBytes)

	if err := r.ParseForm(); err != nil {
		oauth2.WriteError(w, oauth2.InvalidRequest, "malformed form body")
		return false
	}

	return true
}

func (h *Handler) answerToken(w http.ResponseWriter, field string, issue func(crdriver.AzureRegistryTokens) (string, error)) {
	tokens, ok := h.registry.(crdriver.AzureRegistryTokens)
	if !ok {
		writeCErr(w, cerrors.NewReason(cerrors.Unimplemented, reasonNotSupported, "the registry issues no tokens"))
		return
	}

	token, err := issue(tokens)
	if err != nil {
		writeCErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{field: token})
}
