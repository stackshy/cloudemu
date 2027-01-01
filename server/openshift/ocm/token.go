package ocm

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
)

// tokenTypeBearer is the token type of every minted SSO token, both in the
// JWT typ claim and in the token response.
const tokenTypeBearer = "Bearer"

// tokenUser is the one account of the emulated organization.
const tokenUser = "cloudemu"

// serveToken returns an SSO access token the provider mints: the gates checked
// the offline token or the client secret of `rosa login`. The token is an
// unsigned JWT: rosa (ocm-sdk-go) parses it without verifying the signature and
// reads exp and typ, and rejects a token that is not a JWT. Its jti is the id the
// provider knows it by.
func (h *Handler) serveToken(w http.ResponseWriter, _ *http.Request) {
	tok := h.be.MintToken()

	writeJSON(w, http.StatusOK, tokenResponse{
		AccessToken: unsignedJWT(map[string]any{
			"jti": tok.ID, "typ": tokenTypeBearer,
			"iat": tok.IssuedAt.Unix(), "exp": tok.ExpiresAt.Unix(),
			"preferred_username": tokenUser, "sub": tokenUser,
		}),
		TokenType: tokenTypeBearer,
		ExpiresIn: int(tok.ExpiresAt.Sub(tok.IssuedAt).Seconds()),
		Scope:     "openid",
	})
}

// unsignedJWT encodes claims as a JWT with "alg":"none" and an empty signature.
func unsignedJWT(claims map[string]any) string {
	enc := base64.RawURLEncoding
	payload, _ := json.Marshal(claims)

	return enc.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`)) + "." + enc.EncodeToString(payload) + "."
}
