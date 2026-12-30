package driver

import (
	"context"
	"time"
)

// AccessTokens is an optional, GCP-only capability: the OAuth 2.0 access
// tokens issued to service accounts. providers/gcp/oauth implements it; the
// GCP auth gate resolves bearer tokens through it.
type AccessTokens interface {
	// IssueAccessToken returns a new token of the service account email that
	// expires after lifetime.
	IssueAccessToken(ctx context.Context, email string, lifetime time.Duration) (*AccessToken, error)
	// AccessToken returns a live token. An unknown, revoked or expired one is
	// a NotFound error.
	AccessToken(ctx context.Context, token string) (*AccessToken, error)
	// RevokeAccessToken ends one token.
	RevokeAccessToken(ctx context.Context, token string)
	// RevokeAccountTokens ends every token of the service account email.
	RevokeAccountTokens(ctx context.Context, email string)
}

// AccessToken is an access token and the service account it acts as.
type AccessToken struct {
	Token   string    `json:"token"`
	Email   string    `json:"email"`
	Expires time.Time `json:"expires"`
}
