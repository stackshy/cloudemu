package sts

import (
	"context"
	"time"

	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// The credentials every session has while auth is not enforced.
const (
	fixedAccessKeyID     = "ASIACLOUDEMU000000000"
	fixedSecretAccessKey = "cloudemuSecretAccessKey0000000000000000"
	fixedSessionToken    = "cloudemu-session-token"
)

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
