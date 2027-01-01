package ecr

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
)

// TestTokenExpiryUsesClock: a token acts as its holder for 12 hours of the
// provider's clock, and the next token drops the expired ones.
func TestTokenExpiryUsesClock(t *testing.T) {
	m, clock := newTestMock()
	holder := &driver.TokenHolder{ARN: "arn:aws:iam::1:user/ci", PolicyEntity: "ci"}

	token, err := m.GetAuthorizationToken(t.Context(), holder)
	require.NoError(t, err)
	assert.Equal(t, clock.Now().Add(12*time.Hour).UTC(), token.ExpiresAt)

	clock.Advance(12*time.Hour - time.Second)

	got, err := m.AuthenticateToken(t.Context(), token.Password)
	require.NoError(t, err)
	assert.Equal(t, *holder, got)

	_, err = m.AuthenticateToken(t.Context(), "cloudemu")
	assert.True(t, cerrors.IsNotFound(err), "a password nobody issued: %v", err)

	clock.Advance(time.Second)

	_, err = m.AuthenticateToken(t.Context(), token.Password)
	assert.True(t, cerrors.IsFailedPrecondition(err), "an expired token: %v", err)

	_, err = m.GetAuthorizationToken(t.Context(), holder)
	require.NoError(t, err)
	assert.Equal(t, 1, m.tokens.Len(), "expired tokens stay stored")
}
