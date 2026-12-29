package databricks

import (
	"cmp"
	"context"
	"slices"
	"strconv"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

var _ driver.GitCredentials = (*Mock)(nil)

// CreateGitCredential creates a Git credential.
func (m *Mock) CreateGitCredential(
	_ context.Context, workspaceID string, cfg driver.GitCredentialConfig,
) (*driver.GitCredential, error) {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	if err := checkGitCredential(cfg); err != nil {
		return nil, err
	}

	c := driver.GitCredential{ID: m.gitCredentialSeq.Add(1), GitCredentialConfig: cfg}
	m.gitCredentials.Set(ws.key(gitCredentialKey(c.ID)), c)

	return &c, nil
}

// GetGitCredential returns a Git credential.
func (m *Mock) GetGitCredential(_ context.Context, workspaceID string, id int64) (*driver.GitCredential, error) {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	c, ok := m.gitCredentials.Get(ws.key(gitCredentialKey(id)))
	if !ok {
		return nil, noSuchGitCredential(id)
	}

	return &c, nil
}

// ListGitCredentials lists the Git credentials, oldest first.
func (m *Mock) ListGitCredentials(_ context.Context, workspaceID string) ([]driver.GitCredential, error) {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	out := []driver.GitCredential{}

	rangeWorkspace(m.gitCredentials, ws, func(_ string, c driver.GitCredential) { out = append(out, c) })
	slices.SortFunc(out, func(a, b driver.GitCredential) int { return cmp.Compare(a.ID, b.ID) })

	return out, nil
}

// UpdateGitCredential replaces the provider and the user name.
func (m *Mock) UpdateGitCredential(_ context.Context, workspaceID string, id int64, cfg driver.GitCredentialConfig) error {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return err
	}
	defer done()

	if err := checkGitCredential(cfg); err != nil {
		return err
	}

	replace := func(driver.GitCredential) driver.GitCredential {
		return driver.GitCredential{ID: id, GitCredentialConfig: cfg}
	}

	if !m.gitCredentials.Update(ws.key(gitCredentialKey(id)), replace) {
		return noSuchGitCredential(id)
	}

	return nil
}

// DeleteGitCredential deletes a Git credential.
func (m *Mock) DeleteGitCredential(_ context.Context, workspaceID string, id int64) error {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return err
	}
	defer done()

	if !m.gitCredentials.Delete(ws.key(gitCredentialKey(id))) {
		return noSuchGitCredential(id)
	}

	return nil
}

func checkGitCredential(cfg driver.GitCredentialConfig) error {
	if cfg.Provider == "" {
		return errors.New(errors.InvalidArgument, "git_provider is required")
	}

	return nil
}

func noSuchGitCredential(id int64) error {
	return errors.Newf(errors.NotFound, "git credential does not exist: %d", id)
}

func gitCredentialKey(id int64) string { return strconv.FormatInt(id, 10) }
