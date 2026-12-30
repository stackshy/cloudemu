package driver

import (
	"context"
	"time"
)

// Sessions is an optional, AWS-only capability: the temporary security
// credentials AWS STS issues. providers/aws/sts implements it; the AWS auth gate
// verifies signatures through it.
type Sessions interface {
	SessionSubjects

	// IssueSession returns new temporary credentials that act as owner and
	// expire after lifetime.
	IssueSession(ctx context.Context, lifetime time.Duration, owner SessionOwner) (*Session, error)
	// AuthenticateSession returns the session of a temporary access key id that
	// was sent with token. An unknown key or another session's token is a
	// NotFound error, an expired session a FailedPrecondition error.
	AuthenticateSession(ctx context.Context, accessKeyID, token string) (*Session, error)
	// SessionOwner returns who a temporary access key id acts as. It checks
	// neither a secret nor the expiry.
	SessionOwner(ctx context.Context, accessKeyID string) (SessionOwner, bool)
}

// Session is one set of temporary credentials.
type Session struct {
	AccessKeyID     string       `json:"accessKeyId"`
	SecretAccessKey string       `json:"secretAccessKey"`
	SessionToken    string       `json:"sessionToken"`
	Expiration      time.Time    `json:"expiration"`
	Owner           SessionOwner `json:"owner"`
}

// SessionOwner is who a session acts as, and whose IAM policies apply to the
// requests signed with it.
type SessionOwner struct {
	// ARN and UserID are the session's own identity (assumed-role/... or the
	// calling user's), as GetCallerIdentity reports it.
	ARN    string `json:"arn"`
	UserID string `json:"userId"`
	// PolicyEntity is the IAM user or role friendly name whose policies govern
	// the session: the assumed role, or the user that called GetSessionToken or
	// GetFederationToken.
	PolicyEntity string `json:"policyEntity,omitempty"`
	// Kind is the kind of credential. A role session's role policies are
	// evaluated strictly: a role with no allowing policy (or no such role) is
	// denied, with none of the no-policy bootstrap leniency a long-term user key
	// gets.
	Kind SessionKind `json:"kind,omitempty"`
	// SessionPolicy and SessionPolicyARNs are the policies the session was
	// requested with: an inline document, and managed policy ARNs separated by
	// spaces. They only take permissions away from the session.
	SessionPolicy     string `json:"sessionPolicy,omitempty"`
	SessionPolicyARNs string `json:"sessionPolicyArns,omitempty"`
}

// SessionKind is the STS operation a temporary credential came from. It
// decides which STS and IAM operations the credential may call.
type SessionKind string

const (
	// SessionNone is not a session: a long-term access key.
	SessionNone SessionKind = ""
	// SessionRole is an AssumeRole-family session.
	SessionRole SessionKind = "role"
	// SessionUser is a GetSessionToken session.
	SessionUser SessionKind = "session-token"
	// SessionFederation is a GetFederationToken session.
	SessionFederation SessionKind = "federation"
)
