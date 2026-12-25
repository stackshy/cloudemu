// Package oauth implements GCP request authentication for the wire server:
// the OAuth2 token endpoint, the access-token store and the bearer-token
// authenticator the auth gate and iamcredentials share.
package oauth

import (
	"crypto/rand"
	"encoding/base64"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
)

const (
	// TokenLifetime is how long an issued access token lives, like Google's.
	TokenLifetime = time.Hour
	// ExpiresIn is the expires_in value Google's token endpoint reports.
	ExpiresIn = 3599

	tokenPrefix    = "ya29.c."
	tokenRandBytes = 48
	// maxTokens bounds the store; expired entries are pruned first.
	maxTokens = 10000
)

type tokenEntry struct {
	email   string
	expires time.Time
}

// Store holds the access tokens the emulator has issued. It is process-local:
// tokens are short-lived like Google's, so a restart simply invalidates them.
type Store struct {
	clock config.Clock

	mu     sync.Mutex
	tokens map[string]tokenEntry
}

// NewStore returns an empty store driven by clock (RealClock when nil).
func NewStore(clock config.Clock) *Store {
	if clock == nil {
		clock = config.RealClock{}
	}

	return &Store{clock: clock, tokens: make(map[string]tokenEntry)}
}

// Issue mints an opaque access token for the service account email. It lives
// ttl from now and returns the token and its expiry.
func (s *Store) Issue(email string, ttl time.Duration) (token string, expires time.Time, err error) {
	buf := make([]byte, tokenRandBytes)
	if _, err = rand.Read(buf); err != nil {
		return "", time.Time{}, err
	}

	token = tokenPrefix + base64.RawURLEncoding.EncodeToString(buf)

	now := s.clock.Now()
	expires = now.Add(ttl)

	s.mu.Lock()
	defer s.mu.Unlock()

	s.pruneLocked(now)

	if len(s.tokens) >= maxTokens {
		s.evictOldestLocked()
	}

	s.tokens[token] = tokenEntry{email: email, expires: expires}

	return token, expires, nil
}

// Lookup returns the service account a live token was issued to. An expired
// token is removed and reported as unknown.
func (s *Store) Lookup(token string) (email string, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	e, found := s.tokens[token]
	if !found {
		return "", false
	}

	if !s.clock.Now().Before(e.expires) {
		delete(s.tokens, token)
		return "", false
	}

	return e.email, true
}

// Revoke drops every token issued to the service account email.
func (s *Store) Revoke(email string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for t, e := range s.tokens {
		if e.email == email {
			delete(s.tokens, t)
		}
	}
}

// drop removes one token.
func (s *Store) drop(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	delete(s.tokens, token)
}

// Len reports how many tokens are held, expired ones included until pruned.
func (s *Store) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return len(s.tokens)
}

func (s *Store) pruneLocked(now time.Time) {
	for t, e := range s.tokens {
		if !now.Before(e.expires) {
			delete(s.tokens, t)
		}
	}
}

func (s *Store) evictOldestLocked() {
	var (
		oldest string
		when   time.Time
		set    bool
	)

	for t, e := range s.tokens {
		if !set || e.expires.Before(when) {
			oldest, when, set = t, e.expires, true
		}
	}

	if set {
		delete(s.tokens, oldest)
	}
}
