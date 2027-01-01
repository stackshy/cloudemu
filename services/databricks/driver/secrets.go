package driver

import "context"

// SecretScopeDatabricks is the backend type of a scope whose secrets
// Databricks itself keeps.
const SecretScopeDatabricks = "DATABRICKS"

// Secrets is the secret scopes of a workspace with their secrets and ACLs.
// It is an optional capability of a DataPlane, found by type assertion.
type Secrets interface {
	CreateSecretScope(ctx context.Context, workspaceID string, scope SecretScope) error
	// DeleteSecretScope deletes a scope with its secrets and ACLs.
	DeleteSecretScope(ctx context.Context, workspaceID, scope string) error
	ListSecretScopes(ctx context.Context, workspaceID string) ([]SecretScope, error)

	// PutSecret creates a secret or replaces its value.
	PutSecret(ctx context.Context, workspaceID, scope, key, value string) error
	DeleteSecret(ctx context.Context, workspaceID, scope, key string) error
	GetSecret(ctx context.Context, workspaceID, scope, key string) (value string, err error)
	ListSecrets(ctx context.Context, workspaceID, scope string) ([]SecretMetadata, error)

	// PutSecretACL creates the ACL of a principal or replaces its permission.
	PutSecretACL(ctx context.Context, workspaceID, scope string, acl SecretACL) error
	DeleteSecretACL(ctx context.Context, workspaceID, scope, principal string) error
	GetSecretACL(ctx context.Context, workspaceID, scope, principal string) (*SecretACL, error)
	ListSecretACLs(ctx context.Context, workspaceID, scope string) ([]SecretACL, error)
}

// SecretScope is a named set of secrets.
type SecretScope struct {
	Name string
	// BackendType is SecretScopeDatabricks when empty at creation.
	BackendType string
}

// SecretMetadata is what a list tells about a secret.
type SecretMetadata struct {
	Key string
	// LastUpdated is the time of the last write, in Unix milliseconds.
	LastUpdated int64
}

// SecretACL is the permission (READ, WRITE or MANAGE) of a principal on a scope.
type SecretACL struct {
	Principal  string
	Permission string
}
