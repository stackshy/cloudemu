package oauth

import (
	"context"
	"crypto/rsa"
	"errors"
	"time"
)

// Errors a Directory reports when it cannot offer a verification key.
var (
	// ErrAccountNotFound means the service account does not exist.
	ErrAccountNotFound = errors.New("service account not found")
	// ErrAccountDisabled means the service account is disabled.
	ErrAccountDisabled = errors.New("service account is disabled")
	// ErrKeyNotFound means the account has no usable key with that id.
	ErrKeyNotFound = errors.New("service account key not found")
	// ErrKeyDisabled means the key is disabled.
	ErrKeyDisabled = errors.New("service account key is disabled")
)

// Directory resolves service-account verification keys and knows the OAuth scopes. The IAM handler
// implements it over the persisted IAM driver, so keys created before a
// snapshot restore still authenticate and a deleted or disabled account or key
// stops authenticating at once.
type Directory interface {
	// VerificationKeys returns the public keys that may have signed a JWT for
	// the service account email. With a non-empty kid it returns exactly that
	// key; with an empty kid it returns every enabled key of the account.
	VerificationKeys(ctx context.Context, email, kid string) ([]*rsa.PublicKey, error)
	// ValidateTokenRequest checks the space-separated scopes of a token request,
	// and targetAudience, which asks for an ID token.
	ValidateTokenRequest(ctx context.Context, scopes, targetAudience string) error
}

func unixTime(sec int64) time.Time { return time.Unix(sec, 0) }
