package driver

import (
	"context"
	"time"
)

// TokenHolder is the AWS caller an ECR authorization token acts as: every
// registry request made with the token is authorized as its holder.
type TokenHolder struct {
	// ARN and UserID identify the caller, as GetCallerIdentity reports it.
	ARN    string `json:"arn,omitempty"`
	UserID string `json:"userId,omitempty"`
	// PolicyEntity is the IAM user or role whose policies apply.
	PolicyEntity string `json:"policyEntity,omitempty"`
	AccessKeyID  string `json:"accessKeyId,omitempty"`
	// SessionKind is the kind of STS session of the caller, empty for a
	// long-term key.
	SessionKind string `json:"sessionKind,omitempty"`
}

// AuthorizationToken is the password docker logs in with as the user AWS.
type AuthorizationToken struct {
	Password      string
	ProxyEndpoint string
	ExpiresAt     time.Time
}

// RegistryCredentials issues and checks the credentials of an ECR registry. It
// is an OPTIONAL capability, discovered by type assertion: Azure and GCP
// registries authenticate with tokens of their own.
type RegistryCredentials interface {
	// GetAuthorizationToken returns a token that acts as holder for 12 hours.
	GetAuthorizationToken(ctx context.Context, holder *TokenHolder) (*AuthorizationToken, error)
	// AuthenticateToken returns who a password acts as. A password the registry
	// did not issue is a NotFound error, an expired one FailedPrecondition.
	AuthenticateToken(ctx context.Context, password string) (TokenHolder, error)
}
