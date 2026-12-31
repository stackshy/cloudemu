package databricks

import (
	"context"
	"fmt"
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

func gitCredentialObjects() workspaceObjects {
	return workspaceObjects{
		lines: 1,
		add: func(ctx context.Context, m *Mock, ws string, n int) error {
			_, err := m.CreateGitCredential(ctx, ws, driver.GitCredentialConfig{Provider: "gitHub", Username: fmt.Sprintf("u%d", n)})

			return err
		},
		read: func(ctx context.Context, m *Mock, ws string) ([]string, error) {
			creds, err := m.ListGitCredentials(ctx, ws)

			return each(creds), err
		},
	}
}

func TestGitCredentialsPerWorkspace(t *testing.T) { checkWorkspaceObjects(t, gitCredentialObjects()) }

func TestGitCredentialsConcurrent(t *testing.T) { checkConcurrentObjects(t, gitCredentialObjects()) }

func TestGitCredentialLifecycle(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	ws := newWorkspace(t, m, "ws-one").WorkspaceID

	made, err := m.CreateGitCredential(ctx, ws, driver.GitCredentialConfig{Provider: "gitHub", Username: "a"})
	requireNoError(t, err)
	requireNoError(t, m.UpdateGitCredential(ctx, ws, made.ID, driver.GitCredentialConfig{Provider: "gitLab", Username: "b"}))

	got, err := m.GetGitCredential(ctx, ws, made.ID)
	requireNoError(t, err)
	assertEqual(t, driver.GitCredential{ID: made.ID, GitCredentialConfig: driver.GitCredentialConfig{Provider: "gitLab", Username: "b"}}, *got)

	_, err = m.CreateGitCredential(ctx, ws, driver.GitCredentialConfig{})
	assertEqual(t, errors.InvalidArgument, errors.GetCode(err))
	assertEqual(t, errors.InvalidArgument, errors.GetCode(m.UpdateGitCredential(ctx, ws, made.ID, driver.GitCredentialConfig{})))

	// Another workspace reaches none of it.
	valid := driver.GitCredentialConfig{Provider: "gitHub"}
	_, err = m.GetGitCredential(ctx, "", made.ID)
	assertEqual(t, errors.NotFound, errors.GetCode(err))
	assertEqual(t, errors.NotFound, errors.GetCode(m.UpdateGitCredential(ctx, "", made.ID, valid)))
	assertEqual(t, errors.NotFound, errors.GetCode(m.DeleteGitCredential(ctx, "", made.ID)))

	requireNoError(t, m.DeleteGitCredential(ctx, ws, made.ID))
	assertEqual(t, errors.NotFound, errors.GetCode(m.DeleteGitCredential(ctx, ws, made.ID)))
}
