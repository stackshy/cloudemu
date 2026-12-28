package oauth

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/stackshy/cloudemu/v2/server/wire/oauth2"
)

const (
	// tokenLifetime is how long a token of the token endpoint lives, like
	// Google's.
	tokenLifetime = time.Hour
	// expiresIn is the expires_in value Google's token endpoint reports.
	expiresIn = 3599
)

// issueVerifiedToken answers a verified assertion with a new access token.
func (h *Handler) issueVerifiedToken(w http.ResponseWriter, r *http.Request, j *parsedJWT) {
	token, err := h.tokens.IssueAccessToken(r.Context(), j.claims.Iss, tokenLifetime)
	if err != nil {
		oauth2.WriteError(w, oauth2.ServerError, "could not issue a token")
		return
	}

	// Checked again: if the account was deleted and re-created since the first
	// lookup, its tokens were revoked before this one was stored.
	if keys, err := h.dir.VerificationKeys(r.Context(), j.claims.Iss, j.header.Kid); err != nil || !j.verify(keys) {
		h.tokens.RevokeAccessToken(r.Context(), token.Token)
		oauth2.WriteError(w, oauth2.InvalidGrant, badSignatureMsg)

		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")

	_ = json.NewEncoder(w).Encode(map[string]any{
		"access_token": token.Token,
		"expires_in":   expiresIn,
		"token_type":   "Bearer",
	})
}
