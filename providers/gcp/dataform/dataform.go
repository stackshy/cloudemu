// Package dataform provides an in-memory mock of the Google Cloud Dataform
// control plane (dataform.googleapis.com/v1beta1). It models the region-scoped
// repository resource with synchronous REST CRUD (no long-running operations).
//
// Each repository's name (full resource path) and createTime are stable,
// server-assigned, output-only fields minted once at create and returned
// unchanged on every read so a Terraform refresh never drifts. The rich nested
// blocks gitRemoteSettings, workspaceCompilationOverrides and
// endUserAuthConfig are checked and stored as JSON.
package dataform

import (
	"cmp"
	"context"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	dfdriver "github.com/stackshy/cloudemu/v2/services/dataform/driver"
)

var _ dfdriver.Dataform = (*Mock)(nil)

const (
	repositoriesColl = "repositories"

	// createTimeFormat is the RFC 3339 layout Dataform stamps createTime with.
	createTimeFormat = time.RFC3339Nano

	// the fields of a repository a patch may name.
	maskDisplayName      = "displayName"
	maskLabels           = "labels"
	maskServiceAccount   = "serviceAccount"
	maskKmsKeyName       = "kmsKeyName"
	maskContainingFolder = "containingFolder"
	maskNpmrc            = "npmrcEnvironmentVariablesSecretVersion"
	maskGitRemote        = "gitRemoteSettings"
	maskWorkspaceOv      = "workspaceCompilationOverrides"
	maskEndUserAuth      = "endUserAuthConfig"

	// maxLabels is the most labels one resource takes.
	maxLabels = 64
)

var (
	// A repository id holds letters, numbers, hyphens and underscores
	// (https://cloud.google.com/dataform/docs/create-repository).
	repositoryIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

	// The formats of the Repository reference of the Dataform REST API.
	secretVersionPattern = regexp.MustCompile(`^projects/[^/]+/secrets/[^/]+/versions/[^/]+$`)
	kmsKeyPattern        = regexp.MustCompile(`^projects/[^/]+/locations/[^/]+/keyRings/[^/]+/cryptoKeys/[^/]+$`)
	folderPattern        = regexp.MustCompile(`^projects/[^/]+/locations/[^/]+/(folders|teamFolders)/[^/]+$`)

	// The label rules of https://cloud.google.com/resource-manager/docs/labels-overview.
	labelKeyPattern   = regexp.MustCompile(`^[\p{Ll}\p{Lo}][\p{Ll}\p{Lo}\p{N}_-]{0,62}$`)
	labelValuePattern = regexp.MustCompile(`^[\p{Ll}\p{Lo}\p{N}_-]{0,63}$`)
)

// Mock is the in-memory Dataform control-plane implementation. Repositories are
// keyed by their full GCP resource name.
type Mock struct {
	mu sync.RWMutex

	repositories *memstore.Store[dfdriver.Repository]
	configs      *memstore.Store[dfdriver.Config] // set ones, by config name

	opts *config.Options

	writes *memstore.Counter // of the whole state, for Generation
}

// New creates a new Dataform mock.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:       writes,
		repositories: memstore.New[dfdriver.Repository](counted),
		configs:      memstore.New[dfdriver.Config](counted),
		opts:         opts,
	}
}

func repoName(project, location, id string) string {
	return "projects/" + project + "/locations/" + location + "/" + repositoriesColl + "/" + id
}

func notFound(name string) error {
	return cerrors.Newf(cerrors.NotFound, "repository %q not found", name)
}

// checkID checks the id of a new repository.
func checkID(id string) error {
	if id == "" {
		return cerrors.New(cerrors.InvalidArgument, "repositoryId is required")
	}

	if !repositoryIDPattern.MatchString(id) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"invalid repositoryId %q: it can only hold letters, numbers, hyphens and underscores", id)
	}

	return nil
}

// checkFormat checks a field that may be left empty against its format.
func checkFormat(field, value string, pattern *regexp.Regexp) error {
	if value == "" || pattern.MatchString(value) {
		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument, "invalid %s %q: it must match %s", field, value, pattern)
}

func checkLabels(labels map[string]string) error {
	if len(labels) > maxLabels {
		return cerrors.Newf(cerrors.InvalidArgument, "a repository can have at most %d labels, got %d", maxLabels, len(labels))
	}

	for _, k := range slices.Sorted(maps.Keys(labels)) {
		if !labelKeyPattern.MatchString(k) {
			return cerrors.Newf(cerrors.InvalidArgument, "invalid label key %q: it must be 1-63 lowercase letters, "+
				"digits, underscores or dashes and start with a letter", k)
		}

		if !labelValuePattern.MatchString(labels[k]) {
			return cerrors.Newf(cerrors.InvalidArgument, "invalid value %q for label %q: it must be at most 63 "+
				"lowercase letters, digits, underscores or dashes", labels[k], k)
		}
	}

	return nil
}

// checkWritten checks the fields of repo that a create or patch wrote.
func checkWritten(repo *dfdriver.Repository, wrote func(field string) bool) error {
	if wrote(maskLabels) {
		if err := checkLabels(repo.Labels); err != nil {
			return err
		}
	}

	if wrote(maskNpmrc) {
		if err := checkFormat(maskNpmrc, repo.NpmrcEnvironmentVariablesSecretVersion, secretVersionPattern); err != nil {
			return err
		}
	}

	if wrote(maskGitRemote) {
		return checkGitRemote(repo.GitRemoteSettings)
	}

	return nil
}

// newRepository checks a create and builds the repository it stores, without
// createTime and the default key.
func newRepository(cfg *dfdriver.RepositoryConfig) (dfdriver.Repository, error) {
	var none dfdriver.Repository

	if err := checkID(cfg.ID); err != nil {
		return none, err
	}

	if cfg.Location == "" {
		return none, cerrors.New(cerrors.InvalidArgument, "location is required")
	}

	clean, err := cleanBlocks(cfg)
	if err != nil {
		return none, err
	}

	err = cmp.Or(
		checkFormat(maskKmsKeyName, clean.KmsKeyName, kmsKeyPattern),
		checkFormat(maskContainingFolder, clean.ContainingFolder, folderPattern),
	)
	if err != nil {
		return none, err
	}

	repo := repositoryFromConfig(&clean)

	err = checkWritten(&repo, func(string) bool { return true })

	return repo, err
}

// CreateRepository provisions a new repository with a stable name and createTime.
func (m *Mock) CreateRepository(_ context.Context, cfg *dfdriver.RepositoryConfig) (*dfdriver.Repository, error) {
	repo, err := newRepository(cfg)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	key := repoName(cfg.Project, cfg.Location, cfg.ID)
	if m.repositories.Has(key) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "repository %q already exists", key)
	}

	if repo.KmsKeyName == "" {
		if defaults, ok := m.configs.Get(configName(cfg.Project, cfg.Location)); ok {
			repo.KmsKeyName = defaults.DefaultKMSKeyName
		}
	}

	repo.CreateTime = m.opts.Clock.Now().UTC().Format(createTimeFormat)
	m.repositories.Set(key, repo)

	out := present(&repo)

	return &out, nil
}

// present returns a copy of a stored repository with its output only fields.
func present(repo *dfdriver.Repository) dfdriver.Repository {
	out := repo.Clone()
	out.EffectiveDefaultBranch = effectiveBranch(out.GitRemoteSettings)

	if out.KmsKeyName != "" {
		out.KMSKeyVersionName = out.KmsKeyName + "/cryptoKeyVersions/1"
	}

	return out
}

// GetRepository returns a repository by identity, cloned.
func (m *Mock) GetRepository(_ context.Context, project, location, id string) (*dfdriver.Repository, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	key := repoName(project, location, id)

	repo, ok := m.repositories.Get(key)
	if !ok {
		return nil, notFound(key)
	}

	out := present(&repo)

	return &out, nil
}

// ListRepositories returns every repository in a project+location, id-ordered.
func (m *Mock) ListRepositories(_ context.Context, project, location string) ([]dfdriver.Repository, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	prefix := "projects/" + project + "/locations/" + location + "/" + repositoriesColl + "/"
	all := m.repositories.SortedValues()
	out := make([]dfdriver.Repository, 0, len(all))

	for i := range all {
		if strings.HasPrefix(repoName(all[i].Project, all[i].Location, all[i].ID), prefix) {
			out = append(out, present(&all[i]))
		}
	}

	return out, nil
}

// ListRepositoriesPage returns one page of a location's repositories in name
// order. The filter of the API has no documented syntax and is not applied.
func (m *Mock) ListRepositoriesPage(ctx context.Context, project, location string, q *dfdriver.ListQuery,
) ([]dfdriver.Repository, string, error) {
	order, err := nameOrder(q.OrderBy)
	if err != nil {
		return nil, "", err
	}

	if q.PageSize < 0 {
		return nil, "", cerrors.New(cerrors.InvalidArgument, "pageSize must not be negative")
	}

	all, err := m.ListRepositories(ctx, project, location)
	if err != nil {
		return nil, "", err
	}

	return pagination.SortedPage(all,
		func(r dfdriver.Repository) []string { return []string{r.ID} }, order, q.PageToken, q.PageSize)
}

// nameOrder reads an orderBy, which can only name the name field.
func nameOrder(orderBy string) (func(a, b []string) int, error) {
	switch strings.Join(strings.Fields(orderBy), " ") {
	case "", "name", "name asc":
		return pagination.Ascending, nil
	case "name desc":
		return pagination.Descending, nil
	default:
		return nil, cerrors.Newf(cerrors.InvalidArgument, "invalid orderBy %q: only name, asc or desc, is supported", orderBy)
	}
}

// PatchRepository applies a masked update over the mutable fields. An empty mask
// replaces every mutable field from cfg. The name, createTime, kmsKeyName and
// containingFolder are fixed at create.
func (m *Mock) PatchRepository(_ context.Context, cfg *dfdriver.RepositoryConfig, mask []string) (*dfdriver.Repository, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := repoName(cfg.Project, cfg.Location, cfg.ID)

	repo, ok := m.repositories.Get(key)
	if !ok {
		return nil, notFound(key)
	}

	next := repo.Clone()
	if err := applyPatch(&next, cfg, mask); err != nil {
		return nil, err
	}

	m.repositories.Set(key, next)

	out := present(&next)

	return &out, nil
}

// DeleteRepository removes a repository. The force flag (child cleanup) is a
// no-op here as the data plane is not emulated.
func (m *Mock) DeleteRepository(_ context.Context, project, location, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := repoName(project, location, id)
	if !m.repositories.Has(key) {
		return notFound(key)
	}

	m.repositories.Delete(key)

	return nil
}

// repositoryFromConfig builds a stored repository from a create config (without
// createTime, which the caller stamps).
func repositoryFromConfig(cfg *dfdriver.RepositoryConfig) dfdriver.Repository {
	return dfdriver.Repository{
		Project: cfg.Project, Location: cfg.Location, ID: cfg.ID,
		DisplayName:                            cfg.DisplayName,
		Labels:                                 maps.Clone(cfg.Labels),
		ServiceAccount:                         cfg.ServiceAccount,
		KmsKeyName:                             cfg.KmsKeyName,
		NpmrcEnvironmentVariablesSecretVersion: cfg.NpmrcEnvironmentVariablesSecretVersion,
		GitRemoteSettings:                      slices.Clone(cfg.GitRemoteSettings),
		WorkspaceCompilationOverrides:          slices.Clone(cfg.WorkspaceCompilationOverrides),
		ContainingFolder:                       cfg.ContainingFolder,
		EndUserAuthConfig:                      slices.Clone(cfg.EndUserAuthConfig),
	}
}

// applyPatch writes the fields of cfg that mask names into repo, all of them
// when the mask is empty, and checks what it wrote.
func applyPatch(repo *dfdriver.Repository, cfg *dfdriver.RepositoryConfig, mask []string) error {
	paths, err := patchPaths(mask)
	if err != nil {
		return err
	}

	clean, err := cleanBlocks(cfg)
	if err != nil {
		return err
	}

	full := len(mask) == 0
	wrote := map[string]bool{}

	for _, path := range paths {
		wrote[path[0]] = true

		if err := patchField(repo, &clean, path, full); err != nil {
			return err
		}
	}

	return checkWritten(repo, func(field string) bool { return wrote[field] })
}

func patchField(repo *dfdriver.Repository, cfg *dfdriver.RepositoryConfig, path []string, full bool) error {
	switch path[0] {
	case maskDisplayName:
		repo.DisplayName = cfg.DisplayName
	case maskLabels:
		repo.Labels = maps.Clone(cfg.Labels)
	case maskServiceAccount:
		repo.ServiceAccount = cfg.ServiceAccount
	case maskNpmrc:
		repo.NpmrcEnvironmentVariablesSecretVersion = cfg.NpmrcEnvironmentVariablesSecretVersion
	case maskKmsKeyName:
		return checkFixed(maskKmsKeyName, repo.KmsKeyName, cfg.KmsKeyName, full)
	case maskContainingFolder:
		return checkFixed(maskContainingFolder, repo.ContainingFolder, cfg.ContainingFolder, full)
	case maskGitRemote:
		return patchBlock(&repo.GitRemoteSettings, cfg.GitRemoteSettings, path[1:])
	case maskWorkspaceOv:
		return patchBlock(&repo.WorkspaceCompilationOverrides, cfg.WorkspaceCompilationOverrides, path[1:])
	case maskEndUserAuth:
		return patchBlock(&repo.EndUserAuthConfig, cfg.EndUserAuthConfig, path[1:])
	}

	return nil
}

// checkFixed refuses a patch that changes a field set at create. A full update
// that leaves the field out keeps it.
func checkFixed(field, current, next string, full bool) error {
	if next == current || (full && next == "") {
		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument, "%s cannot be changed after the repository is created", field)
}
