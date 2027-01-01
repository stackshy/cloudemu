package driver

import "context"

// Repos is the Git folders of a workspace.
// It is an optional capability of a DataPlane, found by type assertion.
type Repos interface {
	CreateRepo(ctx context.Context, workspaceID string, cfg RepoConfig) (*Repo, error)
	GetRepo(ctx context.Context, workspaceID string, id int64) (*Repo, error)
	// ListRepos lists the repos in path order.
	ListRepos(ctx context.Context, workspaceID string) ([]Repo, error)
	// UpdateRepo checks out a branch or a tag and returns the repo.
	UpdateRepo(ctx context.Context, workspaceID string, id int64, ref RepoRef) (*Repo, error)
	DeleteRepo(ctx context.Context, workspaceID string, id int64) error
}

// RepoConfig is the settings of a new repo.
type RepoConfig struct {
	URL      string
	Provider string
	Path     string // derived from URL when empty
}

// RepoRef is what a repo has checked out: a branch or a tag, not both.
type RepoRef struct {
	Branch string
	Tag    string
}

// Repo is a Git folder.
type Repo struct {
	ID int64
	RepoConfig
	RepoRef
	HeadCommit string
}
