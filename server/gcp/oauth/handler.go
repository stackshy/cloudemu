package oauth

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
)

//nolint:gosec // G101: public OAuth2 grant-type and endpoint URLs, not credentials.
const (
	grantTypeJWTBearer = "urn:ietf:params:oauth:grant-type:jwt-bearer"

	maxFormBytes = 1 << 20
	// maxAssertionLifetime and clockSkew follow Google's JWT-bearer rules.
	maxAssertionLifetime = time.Hour
	clockSkew            = 5 * time.Minute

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
		scheme = "https"
	}

	return scheme + "://" + r.Host + "/token"
}

// Handler serves the OAuth2 token endpoint (jwt-bearer grant), the way
// oauth2.googleapis.com does, for emulator-created service-account keys.
type Handler struct {
	store *Store
	dir   Directory
	clock config.Clock
}

// NewHandler builds the token endpoint handler.
func NewHandler(store *Store, dir Directory, clock config.Clock) *Handler {
	if clock == nil {
		clock = config.RealClock{}
	}

	return &Handler{store: store, dir: dir, clock: clock}
}

// Matches reports whether the handler serves r.
func (h *Handler) Matches(r *http.Request) bool {
	return h.claims(r)
}

// claims accepts POSTs to the token endpoint paths.
func (*Handler) claims(r *http.Request) bool {
	return r.Method == http.MethodPost && IsTokenPath(r.URL.Path)
}

// Routes declares the token endpoint.
func (h *Handler) Routes() []server.Route {
	return sharedpath.Routes("oauth2", h.claims, TokenPaths()...)
}

// ServeHTTP runs the jwt-bearer grant.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)

	form := url.Values{}

	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
		if err := r.ParseForm(); err != nil {
			writeOAuthError(w, http.StatusBadRequest, "invalid_request", "Malformed request body.")
			return
		}

		form = r.PostForm
	}

	grant := form.Get("grant_type")

	switch {
	case grant == "":
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "Missing required parameter: grant_type")
		return
	case grant != grantTypeJWTBearer:
		writeOAuthError(w, http.StatusBadRequest, "unsupported_grant_type", "Invalid grant_type: "+grant)
		return
	case form.Get("assertion") == "":
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "Missing required parameter: assertion")
		return
	}

	h.jwtBearer(w, r, form.Get("assertion"))
}

func (h *Handler) jwtBearer(w http.ResponseWriter, r *http.Request, assertion string) {
	j, err := parseJWT(assertion)
	if err != nil || j.claims.Iss == "" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", badSignatureMsg)
		return
	}

	if j.claims.Sub != "" && j.claims.Sub != j.claims.Iss {
		writeOAuthError(w, http.StatusUnauthorized, "unauthorized_client", unauthorizedClientMsg)
		return
	}

	if !acceptedAudience(j.claims.Aud, r.Host) {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "Invalid JWT: Audience is not the token endpoint.")
		return
	}

	if !h.timesValid(&j.claims) {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", shortLivedMsg)
		return
	}

	keys, err := h.dir.VerificationKeys(r.Context(), j.claims.Iss, j.header.Kid)
	if err != nil {
		writeKeyError(w, err)
		return
	}

	if !j.verify(keys) {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", badSignatureMsg)
		return
	}

	h.issueVerifiedToken(w, r, j)
}

func (h *Handler) issueVerifiedToken(w http.ResponseWriter, r *http.Request, j *parsedJWT) {
	token, _, err := h.store.Issue(j.claims.Iss, TokenLifetime)
	if err != nil {
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "could not issue a token")
		return
	}

	// Checked again: if the account was deleted and re-created since the first
	// lookup, its tokens were revoked before this one was stored.
	if keys, err := h.dir.VerificationKeys(r.Context(), j.claims.Iss, j.header.Kid); err != nil || !j.verify(keys) {
		h.store.drop(token)
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", badSignatureMsg)

		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")

	_ = json.NewEncoder(w).Encode(map[string]any{
		"access_token": token,
		"expires_in":   ExpiresIn,
		"token_type":   "Bearer",
	})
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
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "Invalid grant: account not found")
	case errors.Is(err, ErrAccountDisabled):
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "Invalid grant: account disabled")
	default:
		// A deleted, disabled or unknown key id looks like a bad signature to
		// the caller, as it does on Google.
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", badSignatureMsg)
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

func writeOAuthError(w http.ResponseWriter, status int, code, desc string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)

	_ = json.NewEncoder(w).Encode(map[string]string{"error": code, "error_description": desc})
}
