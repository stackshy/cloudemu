package databricks

import (
	"context"
	"fmt"
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

func repoObjects() workspaceObjects {
	return workspaceObjects{
		lines: 1,
		add: func(ctx context.Context, m *Mock, ws string, n int) error {
			_, err := m.CreateRepo(ctx, ws, driver.RepoConfig{URL: fmt.Sprintf("https://example.com/r%d.git", n), Provider: "gitHub"})

			return err
		},
		read: func(ctx context.Context, m *Mock, ws string) ([]string, error) {
			repos, err := m.ListRepos(ctx, ws)

			return each(repos), err
		},
	}
}

func TestReposPerWorkspace(t *testing.T) { checkWorkspaceObjects(t, repoObjects()) }

func TestReposConcurrent(t *testing.T) { checkConcurrentObjects(t, repoObjects()) }

func TestRepoLifecycle(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	made, err := m.CreateRepo(ctx, "", driver.RepoConfig{URL: "https://example.com/demo.git/", Provider: "gitHub"})
	requireNoError(t, err)
	assertEqual(t, "/Repos/cloudemu/demo", made.Path)
	assertEqual(t, driver.RepoRef{Branch: "main"}, made.RepoRef)

	first, err := m.CreateRepo(ctx, "", driver.RepoConfig{URL: "/", Provider: "gitHub", Path: "/Repos/a/first"})
	requireNoError(t, err)

	list, err := m.ListRepos(ctx, "")
	requireNoError(t, err)
	assertEqual(t, 2, len(list))
	assertEqual(t, first.ID, list[0].ID)

	// A tag replaces the branch, and an empty ref keeps what is checked out.
	for _, step := range []struct{ set, want driver.RepoRef }{
		{driver.RepoRef{Tag: "v1"}, driver.RepoRef{Tag: "v1"}},
		{driver.RepoRef{}, driver.RepoRef{Tag: "v1"}},
		{driver.RepoRef{Branch: "dev"}, driver.RepoRef{Branch: "dev"}},
	} {
		got, err := m.UpdateRepo(ctx, "", made.ID, step.set)
		requireNoError(t, err)
		assertEqual(t, step.want, got.RepoRef)
	}

	got, err := m.GetRepo(ctx, "", made.ID)
	requireNoError(t, err)
	assertEqual(t, "dev", got.Branch)
	requireNoError(t, m.DeleteRepo(ctx, "", made.ID))

	_, err = m.GetRepo(ctx, "", made.ID)
	assertEqual(t, errors.NotFound, errors.GetCode(err))
	_, err = m.UpdateRepo(ctx, "", made.ID, driver.RepoRef{Branch: "x"})
	assertEqual(t, errors.NotFound, errors.GetCode(err))
	assertEqual(t, errors.NotFound, errors.GetCode(m.DeleteRepo(ctx, "", made.ID)))

	for _, cfg := range []driver.RepoConfig{{Provider: "gitHub"}, {URL: "https://example.com/x"}} {
		_, err = m.CreateRepo(ctx, "", cfg)
		assertEqual(t, errors.InvalidArgument, errors.GetCode(err))
	}
}
