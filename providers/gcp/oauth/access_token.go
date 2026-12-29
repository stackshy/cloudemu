package oauth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

const (
	tokenPrefix    = "ya29.c."
	tokenRandBytes = 48
	// maxTokens bounds the store; expired tokens go first, then the one that
	// expires next.
	maxTokens = 10000
)

// IssueAccessToken implements driver.AccessTokens.
func (m *Mock) IssueAccessToken(_ context.Context, email string, lifetime time.Duration) (*driver.AccessToken, error) {
	buf := make([]byte, tokenRandBytes)
	if _, err := rand.Read(buf); err != nil {
		return nil, cerrors.Newf(cerrors.Internal, "could not generate an access token: %v", err)
	}

	now := m.opts.Clock.Now().UTC()
	t := driver.AccessToken{
		Token:   tokenPrefix + base64.RawURLEncoding.EncodeToString(buf),
		Email:   email,
		Expires: now.Add(lifetime),
	}

	m.issueMu.Lock()
	defer m.issueMu.Unlock()

	m.drop(func(old *driver.AccessToken) bool { return !now.Before(old.Expires) })

	if m.tokens.Len() >= maxTokens {
		m.evictNext()
	}

	m.tokens.Set(t.Token, t)

	return &t, nil
}

// AccessToken implements driver.AccessTokens.
//
//cloudemu:nointercept the auth gate's check before the intercepted call; no Google Cloud operation
func (m *Mock) AccessToken(_ context.Context, token string) (*driver.AccessToken, error) {
	t, ok := m.tokens.Get(token)
	if !ok || !m.opts.Clock.Now().Before(t.Expires) {
		return nil, cerrors.New(cerrors.NotFound, "the access token is unknown or expired")
	}

	return &t, nil
}

// RevokeAccessToken implements driver.AccessTokens.
//
//cloudemu:nointercept takes back a token inside the call that issued it; no Google Cloud operation
func (m *Mock) RevokeAccessToken(_ context.Context, token string) {
	m.tokens.Delete(token)
}

// RevokeAccountTokens implements driver.AccessTokens.
//
//cloudemu:nointercept a step of the intercepted account create; no Google Cloud operation
func (m *Mock) RevokeAccountTokens(_ context.Context, email string) {
	m.drop(func(t *driver.AccessToken) bool { return t.Email == email })
}

// drop removes the tokens match reports.
func (m *Mock) drop(match func(t *driver.AccessToken) bool) {
	// The callback returns no error, so DeleteWhere returns none.
	_, _ = m.tokens.DeleteWhere(func(_ string, t driver.AccessToken) (bool, error) { return match(&t), nil })
}

// evictNext removes the token that expires next.
func (m *Mock) evictNext() {
	var next driver.AccessToken

	for _, t := range m.tokens.All() {
		if next.Token == "" || t.Expires.Before(next.Expires) {
			next = t
		}
	}

	m.tokens.Delete(next.Token)
}
