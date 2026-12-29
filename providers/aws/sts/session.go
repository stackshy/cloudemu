package sts

import (
	"cmp"
	"context"
	"crypto/subtle"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

const (
	// defaultLifetime is the lifetime of a session issued without one.
	defaultLifetime = time.Hour
	// minLifetime is the shortest session. A role session lasts at most
	// maxRoleLifetime, one a user mints for itself maxUserLifetime.
	minLifetime     = 15 * time.Minute
	maxRoleLifetime = 12 * time.Hour
	maxUserLifetime = 36 * time.Hour
	// expiredRetention is how long an expired session is kept, so its holder is
	// told that it expired and not that it never existed.
	expiredRetention = 24 * time.Hour
	// maxKeyIDAttempts bounds the retries when a freshly drawn access key id is
	// already taken. With 80 random bits a single collision is already unlikely.
	maxKeyIDAttempts = 5
)

// IssueSession implements driver.Sessions. Every session has its own random
// access key id, secret and token, whether auth is enforced or not: the key id
// is what tells two callers apart. A failure of the random source is an error,
// never a predictable credential. It also drops the sessions that expired long
// ago.
func (m *Mock) IssueSession(_ context.Context, lifetime time.Duration, owner driver.SessionOwner) (*driver.Session, error) {
	if err := checkSessionPolicies(&owner); err != nil {
		return nil, err
	}

	if lifetime == 0 {
		lifetime = defaultLifetime
	}

	if err := checkLifetime(lifetime, owner.Kind); err != nil {
		return nil, err
	}

	now := m.opts.Clock.Now().UTC()

	secret, err := idgen.SecretAccessKey()
	if err != nil {
		return nil, cerrors.Newf(cerrors.Internal, "could not generate temporary credentials: %v", err)
	}

	token, err := idgen.SessionToken()
	if err != nil {
		return nil, cerrors.Newf(cerrors.Internal, "could not generate temporary credentials: %v", err)
	}

	s := driver.Session{SecretAccessKey: secret, SessionToken: token, Expiration: now.Add(lifetime), Owner: owner}

	if _, err = m.sessions.DeleteWhere(func(_ string, old driver.Session) (bool, error) {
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

// checkLifetime refuses a lifetime outside the range STS has for the kind of
// session.
func checkLifetime(lifetime time.Duration, kind driver.SessionKind) error {
	longest := maxUserLifetime
	if kind == driver.SessionRole {
		longest = maxRoleLifetime
	}

	bound, limit := "greater", minLifetime

	switch {
	case lifetime < minLifetime:
	case lifetime > longest:
		bound, limit = "less", longest
	default:
		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument, "1 validation error detected: Value '%d' at 'durationSeconds' failed to satisfy constraint: "+
		"Member must have value %s than or equal to %d", int64(lifetime/time.Second), bound, int64(limit/time.Second))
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

// SessionOwner implements driver.Sessions.
//
//cloudemu:nointercept resolves the caller around the intercepted call; no AWS operation
func (m *Mock) SessionOwner(_ context.Context, accessKeyID string) (driver.SessionOwner, bool) {
	s, ok := m.sessions.Get(accessKeyID)

	return s.Owner, ok
}

// The names a request gets that leaves them out.
const (
	defaultRole          = "cloudemu-role"
	defaultSessionName   = "cloudemu-session"
	defaultProvider      = "cloudemu.local"
	defaultFederatedUser = "cloudemu-federated"
)

// AssumedRole implements driver.SessionSubjects. The role name is the last
// element of the path in the ARN.
//
//cloudemu:nointercept names the caller of an operation; no STS operation
func (*Mock) AssumedRole(_ context.Context, roleARN, sessionName string) (role, session string) {
	name := roleARN
	if _, after, ok := strings.Cut(roleARN, ":role/"); ok {
		name = after
	}

	name = strings.TrimRight(name, "/")
	name = name[strings.LastIndex(name, "/")+1:]

	return cmp.Or(name, defaultRole), cmp.Or(sessionName, defaultSessionName)
}

// WebIdentityProvider implements driver.SessionSubjects.
//
//cloudemu:nointercept names the caller of an operation; no STS operation
func (*Mock) WebIdentityProvider(_ context.Context, provider string) string {
	return cmp.Or(provider, defaultProvider)
}

// FederatedUser implements driver.SessionSubjects.
//
//cloudemu:nointercept names the caller of an operation; no STS operation
func (*Mock) FederatedUser(_ context.Context, name string) string {
	return cmp.Or(name, defaultFederatedUser)
}
