package driver

import "context"

// GitCredentials is the Git credentials of a workspace.
// It is an optional capability of a DataPlane, found by type assertion.
type GitCredentials interface {
	CreateGitCredential(ctx context.Context, workspaceID string, cfg GitCredentialConfig) (*GitCredential, error)
	GetGitCredential(ctx context.Context, workspaceID string, id int64) (*GitCredential, error)
	ListGitCredentials(ctx context.Context, workspaceID string) ([]GitCredential, error)
	// UpdateGitCredential replaces the provider and the user name.
	UpdateGitCredential(ctx context.Context, workspaceID string, id int64, cfg GitCredentialConfig) error
	DeleteGitCredential(ctx context.Context, workspaceID string, id int64) error
}

// GitCredentialConfig is the settings of a Git credential. It has no access
// token: Databricks never tells it and the emulator clones nothing.
type GitCredentialConfig struct {
	Provider string
	Username string
}

// GitCredential is a stored Git credential.
type GitCredential struct {
	ID int64
	GitCredentialConfig
}
