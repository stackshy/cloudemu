package databricks

import (
	"cmp"
	"context"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

var _ driver.Repos = (*Mock)(nil)

const (
	// What a new repo has checked out. Nothing is cloned, so the commit is a
	// placeholder.
	defaultBranch = "main"
	headCommit    = "0000000000000000000000000000000000000000"

	// reposDir holds the repos created without a path.
	reposDir = "/Repos/cloudemu"
)

// CreateRepo creates a repo with its default branch checked out.
func (m *Mock) CreateRepo(_ context.Context, workspaceID string, cfg driver.RepoConfig) (*driver.Repo, error) {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	switch {
	case cfg.URL == "":
		return nil, errors.New(errors.InvalidArgument, "url is required")
	case cfg.Provider == "":
		return nil, errors.New(errors.InvalidArgument, "provider is required")
	}

	r := driver.Repo{ID: m.repoSeq.Add(1), RepoConfig: cfg, RepoRef: driver.RepoRef{Branch: defaultBranch}, HeadCommit: headCommit}
	r.Path = cmp.Or(cfg.Path, defaultRepoPath(cfg.URL, r.ID))
	m.repos.Set(ws.key(repoKey(r.ID)), r)

	return &r, nil
}

// GetRepo returns a repo.
func (m *Mock) GetRepo(_ context.Context, workspaceID string, id int64) (*driver.Repo, error) {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	r, ok := m.repos.Get(ws.key(repoKey(id)))
	if !ok {
		return nil, errNoSuchRepo(id)
	}

	return &r, nil
}

// ListRepos lists the repos in path order, the order pages of them need.
func (m *Mock) ListRepos(_ context.Context, workspaceID string) ([]driver.Repo, error) {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	out := []driver.Repo{}

	rangeWorkspace(m.repos, ws, func(_ string, r driver.Repo) { out = append(out, r) })
	slices.SortFunc(out, func(a, b driver.Repo) int {
		return cmp.Or(strings.Compare(a.Path, b.Path), cmp.Compare(a.ID, b.ID))
	})

	return out, nil
}

// UpdateRepo checks out a branch or a tag. An empty ref changes nothing.
func (m *Mock) UpdateRepo(_ context.Context, workspaceID string, id int64, ref driver.RepoRef) (*driver.Repo, error) {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	var out driver.Repo

	if !m.repos.Update(ws.key(repoKey(id)), func(r driver.Repo) driver.Repo {
		switch {
		case ref.Tag != "":
			r.RepoRef = driver.RepoRef{Tag: ref.Tag}
		case ref.Branch != "":
			r.RepoRef = driver.RepoRef{Branch: ref.Branch}
		}

		out = r

		return r
	}) {
		return nil, errNoSuchRepo(id)
	}

	return &out, nil
}

// DeleteRepo deletes a repo.
func (m *Mock) DeleteRepo(_ context.Context, workspaceID string, id int64) error {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return err
	}
	defer done()

	if !m.repos.Delete(ws.key(repoKey(id))) {
		return errNoSuchRepo(id)
	}

	return nil
}

// defaultRepoPath names a repo after the last segment of its URL, or after its
// id when there is none.
func defaultRepoPath(url string, id int64) string {
	name := strings.TrimRight(url, "/")
	name = strings.TrimSuffix(name[strings.LastIndex(name, "/")+1:], ".git")

	return path.Join(reposDir, cmp.Or(name, "repo-"+repoKey(id)))
}

func repoKey(id int64) string { return strconv.FormatInt(id, 10) }

func errNoSuchRepo(id int64) error { return errors.Newf(errors.NotFound, "repo %d does not exist", id) }
