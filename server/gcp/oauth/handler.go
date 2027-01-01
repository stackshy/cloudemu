// Package oauth implements GCP request authentication for the wire server:
// the OAuth2 token endpoint and the bearer-token authenticator of the auth
// gate. The tokens are state of the GCP provider (iamdriver.AccessTokens).
package oauth

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire/oauth2"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

//nolint:gosec // G101: public OAuth2 grant-type and endpoint URLs, not credentials.
const (
	grantTypeJWTBearer = "urn:ietf:params:oauth:grant-type:jwt-bearer"

	maxFormBytes = 1 << 20
	// maxAssertionLifetime and clockSkew follow Google's JWT-bearer rules.
	maxAssertionLifetime = time.Hour
	clockSkew            = 5 * time.Minute

	schemeHTTPS = "https"

	googleTokenAudience   = "https://oauth2.googleapis.com/token"
	googleV4TokenAudience = "https://www.googleapis.com/oauth2/v4/token"

	badSignatureMsg = "Invalid JWT Signature."
	shortLivedMsg   = "Invalid JWT: Token must be a short-lived token (60 minutes) and in a reasonable timeframe. " +
		"Check your iat and exp values in the JWT claim."
	unauthorizedClientMsg = "Client is unauthorized to retrieve access tokens using this method, " +
		"or client not authorized for any of the scopes requested."
)

// TokenPaths are the paths that serve the OAuth2 token endpoint.
func TokenPaths() []string {
	return []string{"/token", "/oauth2/v4/token", "/oauth2/v3/token"}
}

// IsTokenPath reports whether path is one of the token endpoint paths.
func IsTokenPath(path string) bool {
	for _, p := range TokenPaths() {
		if path == p {
			return true
		}
	}

	return false
}

// TokenURI is the token_uri an emulator-created key file carries for the
// request that created it.
func TokenURI(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = schemeHTTPS
	}

	return scheme + "://" + r.Host + "/token"
}

// Handler serves the OAuth2 token endpoint (jwt-bearer grant), the way
// oauth2.googleapis.com does, for emulator-created service-account keys.
type Handler struct {
	tokens iamdriver.AccessTokens
	dir    Directory
	clock  config.Clock
}

// NewHandler builds the token endpoint handler, which issues its tokens
// through tokens. clock checks the times of an assertion.
func NewHandler(tokens iamdriver.AccessTokens, dir Directory, clock config.Clock) *Handler {
	return &Handler{tokens: tokens, dir: dir, clock: clock}
}

// claims accepts POSTs to the token endpoint paths.
func (*Handler) claims(r *http.Request) bool {
	return r.Method == http.MethodPost && IsTokenPath(r.URL.Path)
}

// Routes declares the token endpoint.
func (h *Handler) Routes() []server.Route {
	return server.WithCodec(oauth2.Codec{}, sharedpath.Routes("oauth2", h.claims, TokenPaths()...))
}

// ServeHTTP runs the jwt-bearer grant.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)

	form := url.Values{}

	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
		if err := r.ParseForm(); err != nil {
			oauth2.WriteError(w, oauth2.InvalidRequest, "Malformed request body.")
			return
		}

		form = r.PostForm
	}

	grant := form.Get("grant_type")

	switch {
	case grant == "":
		oauth2.WriteError(w, oauth2.InvalidRequest, "Missing required parameter: grant_type")
		return
	case grant != grantTypeJWTBearer:
		oauth2.WriteError(w, oauth2.UnsupportedGrantType, "Invalid grant_type: "+grant)
		return
	case form.Get("assertion") == "":
		oauth2.WriteError(w, oauth2.InvalidRequest, "Missing required parameter: assertion")
		return
	}

	h.jwtBearer(w, r, form.Get("assertion"))
}

func (h *Handler) jwtBearer(w http.ResponseWriter, r *http.Request, assertion string) {
	j, err := parseJWT(assertion)
	if err != nil || j.claims.Iss == "" {
		oauth2.WriteError(w, oauth2.InvalidGrant, badSignatureMsg)
		return
	}

	if j.claims.Sub != "" && j.claims.Sub != j.claims.Iss {
		oauth2.WriteError(w, oauth2.UnauthorizedClient, unauthorizedClientMsg)
		return
	}

	if !acceptedAudience(j.claims.Aud, r.Host) {
		oauth2.WriteError(w, oauth2.InvalidGrant, "Invalid JWT: Audience is not the token endpoint.")
		return
	}

	if !h.timesValid(&j.claims) {
		oauth2.WriteError(w, oauth2.InvalidGrant, shortLivedMsg)
		return
	}

	keys, err := h.dir.VerificationKeys(r.Context(), j.claims.Iss, j.header.Kid)
	if err != nil {
		writeKeyError(w, err)
		return
	}

	if !j.verify(keys) {
		oauth2.WriteError(w, oauth2.InvalidGrant, badSignatureMsg)
		return
	}

	if err := h.dir.ValidateTokenRequest(r.Context(), j.claims.Scope, j.claims.TargetAudience); err != nil {
		writeRequestError(w, err)
		return
	}

	h.issueVerifiedToken(w, r, j)
}

// timesValid applies Google's iat/exp rules: both present, at most an hour
// apart, and within five minutes of now.
func (h *Handler) timesValid(c *Claims) bool {
	if c.Iat <= 0 || c.Exp <= 0 || c.Exp-c.Iat > int64(maxAssertionLifetime/time.Second) {
		return false
	}

	now := h.clock.Now()

	return !unixTime(c.Iat).After(now.Add(clockSkew)) && !unixTime(c.Exp).Before(now.Add(-clockSkew))
}

func writeKeyError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrAccountNotFound):
		oauth2.WriteError(w, oauth2.InvalidGrant, "Invalid grant: account not found")
	case errors.Is(err, ErrAccountDisabled):
		oauth2.WriteError(w, oauth2.InvalidGrant, "Invalid grant: account disabled")
	default:
		// A deleted, disabled or unknown key id looks like a bad signature to
		// the caller, as it does on Google.
		oauth2.WriteError(w, oauth2.InvalidGrant, badSignatureMsg)
	}
}

// writeRequestError translates the two validation errors specific to this grant.
func writeRequestError(w http.ResponseWriter, err error) {
	switch cerrors.GetCode(err) {
	case cerrors.InvalidArgument:
		oauth2.WriteError(w, oauth2.InvalidScope, cerrors.Message(err))
	case cerrors.Unimplemented:
		oauth2.WriteError(w, oauth2.InvalidRequest, cerrors.Message(err))
	default:
		oauth2.WriteCErr(w, err)
	}
}

// acceptedAudience reports whether aud names a token endpoint: Google's own, or
// one of the emulator's token paths on the host the request arrived on.
func acceptedAudience(aud, host string) bool {
	if aud == googleTokenAudience || aud == googleV4TokenAudience {
		return true
	}

	u, err := url.Parse(aud)
	if err != nil || u.Host == "" {
		return false
	}

	return strings.EqualFold(u.Host, host) && IsTokenPath(u.Path)
}
