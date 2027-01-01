package driver

import (
	"context"
	"time"
)

// Tokens is the personal access tokens of a workspace.
// It is an optional capability of a DataPlane, found by type assertion.
type Tokens interface {
	// CreateToken returns a new token with its value, which no later call
	// tells. A lifetime of 0 means the token does not expire.
	CreateToken(ctx context.Context, workspaceID, comment string, lifetime time.Duration) (value string, info *TokenInfo, err error)
	ListTokens(ctx context.Context, workspaceID string) ([]TokenInfo, error)
	DeleteToken(ctx context.Context, workspaceID, tokenID string) error
}

// TokenInfo describes a personal access token. Times are Unix milliseconds.
type TokenInfo struct {
	ID        string
	Comment   string
	CreatedAt int64
	ExpiresAt int64 // 0 for a token that does not expire
}
