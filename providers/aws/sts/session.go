package sts

import (
	"context"
	"crypto/subtle"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

const (
	// defaultLifetime is the lifetime of a session issued without one.
	defaultLifetime = time.Hour
	// expiredRetention is how long an expired session is kept, so its holder is
	// told that it expired and not that it never existed.
	expiredRetention = 24 * time.Hour
	// maxKeyIDAttempts bounds the retries when a freshly drawn access key id is
	// already taken. With 80 random bits a single collision is already unlikely.
	maxKeyIDAttempts = 5
)

// The credentials every session has while auth is not enforced.
const (
	fixedAccessKeyID     = "ASIACLOUDEMU000000000"
	fixedSecretAccessKey = "cloudemuSecretAccessKey0000000000000000"
	fixedSessionToken    = "cloudemu-session-token"
)

// IssueSession implements driver.Sessions. With auth enforced every session
// has its own random access key id, secret and token, and a failure of the
// random source is an error, never a predictable credential. Otherwise every
// session has the same fixed credentials, which AuthenticateSession never
// accepts. It also drops the sessions that expired long ago.
func (m *Mock) IssueSession(_ context.Context, lifetime time.Duration, owner driver.SessionOwner) (*driver.Session, error) {
	if lifetime <= 0 {
		lifetime = defaultLifetime
	}

	now := m.opts.Clock.Now().UTC()

	if !m.opts.EnforceAuth {
		return m.issueFixed(now.Add(lifetime), owner), nil
	}

	secret, err := idgen.SecretAccessKey()
	if err != nil {
		return nil, cerrors.Newf(cerrors.Internal, "could not generate temporary credentials: %v", err)
	}

	token, err := idgen.SessionToken()
	if err != nil {
		return nil, cerrors.Newf(cerrors.Internal, "could not generate temporary credentials: %v", err)
	}

	s := driver.Session{SecretAccessKey: secret, SessionToken: token, Expiration: now.Add(lifetime), Owner: owner}

	if _, err := m.sessions.DeleteWhere(func(_ string, old driver.Session) (bool, error) {
		return now.After(old.Expiration.Add(expiredRetention)), nil
	}); err != nil {
		return nil, err
	}

	for range maxKeyIDAttempts {
		if s.AccessKeyID, err = idgen.TempAccessKeyID(); err != nil {
			return nil, cerrors.Newf(cerrors.Internal, "could not generate temporary credentials: %v", err)
		}

		if m.sessions.SetIfAbsent(s.AccessKeyID, s) {
			return &s, nil
		}
	}

	return nil, cerrors.New(cerrors.Internal, "could not generate a unique temporary access key id")
}

// AuthenticateSession implements driver.Sessions.
//
//cloudemu:nointercept the auth gate's check before the intercepted call; no AWS operation
func (m *Mock) AuthenticateSession(_ context.Context, accessKeyID, token string) (*driver.Session, error) {
	s, ok := m.sessions.Get(accessKeyID)
	if !ok || token == "" || subtle.ConstantTimeCompare([]byte(token), []byte(s.SessionToken)) != 1 {
		return nil, cerrors.New(cerrors.NotFound, "the security token is invalid")
	}

	if m.opts.Clock.Now().After(s.Expiration) {
		return nil, cerrors.New(cerrors.FailedPrecondition, "the security token is expired")
	}

	return &s, nil
}

// issueFixed returns the fixed credentials and remembers owner as who they
// stand for. Every session shares the one access key id, so the latest owner
// wins.
func (m *Mock) issueFixed(expiration time.Time, owner driver.SessionOwner) *driver.Session {
	m.identities.Set(fixedAccessKeyID, owner)

	return &driver.Session{
		AccessKeyID:     fixedAccessKeyID,
		SecretAccessKey: fixedSecretAccessKey,
		SessionToken:    fixedSessionToken,
		Expiration:      expiration,
		Owner:           owner,
	}
}

// SessionOwner implements driver.Sessions.
//
//cloudemu:nointercept resolves the caller around the intercepted call; no AWS operation
func (m *Mock) SessionOwner(_ context.Context, accessKeyID string) (driver.SessionOwner, bool) {
	if s, ok := m.sessions.Get(accessKeyID); ok {
		return s.Owner, true
	}

	return m.identities.Get(accessKeyID)
}
