package dataform_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/gcp/dataform"
	dfdriver "github.com/stackshy/cloudemu/v2/services/dataform/driver"
)

func newMock() *dataform.Mock {
	return dataform.New(config.NewOptions())
}

func requireNoError(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func assertEqual(t *testing.T, got, want string) {
	t.Helper()

	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func baseConfig() *dfdriver.RepositoryConfig {
	return &dfdriver.RepositoryConfig{
		Project: "proj", Location: "us-central1", ID: "repo1",
		DisplayName:       "My Repo",
		Labels:            map[string]string{"env": "dev"},
		GitRemoteSettings: json.RawMessage(`{"url":"https://github.com/x/y.git","defaultBranch":"main"}`),
		WorkspaceCompilationOverrides: json.RawMessage(
			`{"defaultDatabase":"db","schemaSuffix":"_dev","tablePrefix":"tp_"}`),
	}
}

func TestCreateGetRoundTrip(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	created, err := m.CreateRepository(ctx, baseConfig())
	requireNoError(t, err)

	assertEqual(t, created.ID, "repo1")

	if created.CreateTime == "" {
		t.Fatal("createTime not minted")
	}

	got, err := m.GetRepository(ctx, "proj", "us-central1", "repo1")
	requireNoError(t, err)

	assertEqual(t, got.DisplayName, "My Repo")
	assertEqual(t, string(got.GitRemoteSettings), string(baseConfig().GitRemoteSettings))
	assertEqual(t, string(got.WorkspaceCompilationOverrides), string(baseConfig().WorkspaceCompilationOverrides))

	// createTime is stable across reads.
	assertEqual(t, got.CreateTime, created.CreateTime)
}

func TestCreateDuplicate(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	_, err := m.CreateRepository(ctx, baseConfig())
	requireNoError(t, err)

	_, err = m.CreateRepository(ctx, baseConfig())
	if !cerrors.IsAlreadyExists(err) {
		t.Fatalf("want AlreadyExists, got %v", err)
	}
}

func TestGetNotFound(t *testing.T) {
	m := newMock()

	_, err := m.GetRepository(context.Background(), "proj", "us-central1", "missing")
	if !cerrors.IsNotFound(err) {
		t.Fatalf("want NotFound, got %v", err)
	}
}

func TestCreateRequiresID(t *testing.T) {
	m := newMock()
	cfg := baseConfig()
	cfg.ID = ""

	_, err := m.CreateRepository(context.Background(), cfg)
	if !cerrors.IsInvalidArgument(err) {
		t.Fatalf("want InvalidArgument, got %v", err)
	}
}

func TestPatchMaskedReplacesOnlyListedFields(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	_, err := m.CreateRepository(ctx, baseConfig())
	requireNoError(t, err)

	// Patch only displayName; git settings must survive.
	patch := &dfdriver.RepositoryConfig{
		Project: "proj", Location: "us-central1", ID: "repo1",
		DisplayName: "Renamed",
	}

	got, err := m.PatchRepository(ctx, patch, []string{"displayName"})
	requireNoError(t, err)

	assertEqual(t, got.DisplayName, "Renamed")
	assertEqual(t, string(got.GitRemoteSettings), string(baseConfig().GitRemoteSettings))

	if got.DisplayName == "" || len(got.Labels) != 1 {
		t.Fatalf("unmentioned fields not preserved: %+v", got)
	}
}

func TestListScopedToLocation(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	_, err := m.CreateRepository(ctx, baseConfig())
	requireNoError(t, err)

	other := baseConfig()
	other.ID = "repo2"
	other.Location = "europe-west1"
	_, err = m.CreateRepository(ctx, other)
	requireNoError(t, err)

	list, err := m.ListRepositories(ctx, "proj", "us-central1")
	requireNoError(t, err)

	if len(list) != 1 || list[0].ID != "repo1" {
		t.Fatalf("expected only repo1 in us-central1, got %+v", list)
	}
}

func TestDeleteThenNotFound(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	_, err := m.CreateRepository(ctx, baseConfig())
	requireNoError(t, err)

	requireNoError(t, m.DeleteRepository(ctx, "proj", "us-central1", "repo1"))

	if err := m.DeleteRepository(ctx, "proj", "us-central1", "repo1"); !cerrors.IsNotFound(err) {
		t.Fatalf("want NotFound on second delete, got %v", err)
	}
}

func TestSnapshotRestore(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	_, err := m.CreateRepository(ctx, baseConfig())
	requireNoError(t, err)

	snap, err := snapshottest.Take(ctx, m, snapshot.Options{})
	requireNoError(t, err)

	restored := newMock()
	requireNoError(t, restored.Restore(ctx, snap))

	got, err := restored.GetRepository(ctx, "proj", "us-central1", "repo1")
	requireNoError(t, err)

	assertEqual(t, got.DisplayName, "My Repo")
	assertEqual(t, string(got.GitRemoteSettings), string(baseConfig().GitRemoteSettings))
}

// TestReadsAreIsolated proves a mutation of a returned repository's raw block
// does not alias stored state.
func TestReadsAreIsolated(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	_, err := m.CreateRepository(ctx, baseConfig())
	requireNoError(t, err)

	got, err := m.GetRepository(ctx, "proj", "us-central1", "repo1")
	requireNoError(t, err)

	got.GitRemoteSettings[0] = 'X'
	got.Labels["env"] = "prod"

	fresh, err := m.GetRepository(ctx, "proj", "us-central1", "repo1")
	requireNoError(t, err)

	assertEqual(t, string(fresh.GitRemoteSettings), string(baseConfig().GitRemoteSettings))
	assertEqual(t, fresh.Labels["env"], "dev")
}

func TestConfigDefaultKeyAndWildcardMask(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	cfg := &dfdriver.Config{Project: "proj", Location: "us-central1", DefaultKMSKeyName: "projects/proj/keys/default"}

	if _, err := m.UpdateConfig(ctx, cfg, []string{"*"}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("wildcard mask = %v, want InvalidArgument", err)
	}

	_, err := m.UpdateConfig(ctx, cfg, nil)
	requireNoError(t, err)

	repo, err := m.CreateRepository(ctx, baseConfig())
	requireNoError(t, err)

	assertEqual(t, repo.KmsKeyName, cfg.DefaultKMSKeyName)

	own := baseConfig()
	own.ID, own.KmsKeyName = "repo2", "projects/proj/locations/us-central1/keyRings/r/cryptoKeys/own"

	repo, err = m.CreateRepository(ctx, own)
	requireNoError(t, err)
	assertEqual(t, repo.KmsKeyName, own.KmsKeyName)
}

func TestPatchNestedPathKeepsTheRestOfTheBlock(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	_, err := m.CreateRepository(ctx, baseConfig())
	requireNoError(t, err)

	got, err := m.PatchRepository(ctx, &dfdriver.RepositoryConfig{
		Project: "proj", Location: "us-central1", ID: "repo1",
		GitRemoteSettings:             json.RawMessage(`{"defaultBranch":"dev"}`),
		WorkspaceCompilationOverrides: json.RawMessage(`{}`),
	}, []string{"git_remote_settings.default_branch", "workspaceCompilationOverrides.tablePrefix"})
	requireNoError(t, err)

	assertEqual(t, string(got.GitRemoteSettings), `{"defaultBranch":"dev","url":"https://github.com/x/y.git"}`)
	assertEqual(t, string(got.WorkspaceCompilationOverrides), `{"defaultDatabase":"db","schemaSuffix":"_dev"}`)
	assertEqual(t, got.EffectiveDefaultBranch, "dev")
}

func TestPatchRejected(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	_, err := m.CreateRepository(ctx, baseConfig())
	requireNoError(t, err)

	const key = "projects/p/locations/l/keyRings/r/cryptoKeys/k"

	tests := []struct {
		name string
		cfg  dfdriver.RepositoryConfig
		mask []string
	}{
		{"unknown path", dfdriver.RepositoryConfig{}, []string{"nope"}},
		{"wildcard", dfdriver.RepositoryConfig{}, []string{"*"}},
		{"unknown nested path", dfdriver.RepositoryConfig{}, []string{"gitRemoteSettings.nope"}},
		{"path below a leaf", dfdriver.RepositoryConfig{}, []string{"displayName.x"}},
		{"add a key", dfdriver.RepositoryConfig{KmsKeyName: key}, []string{"kmsKeyName"}},
		{"add a key, no mask", dfdriver.RepositoryConfig{KmsKeyName: key}, nil},
		{"move folders", dfdriver.RepositoryConfig{ContainingFolder: "projects/p/locations/l/folders/f"}, []string{"containingFolder"}},
		{"clear the url", dfdriver.RepositoryConfig{}, []string{"gitRemoteSettings.url"}},
		{"bad secret", dfdriver.RepositoryConfig{NpmrcEnvironmentVariablesSecretVersion: "x"},
			[]string{"npmrcEnvironmentVariablesSecretVersion"}},
		{"bad label", dfdriver.RepositoryConfig{Labels: map[string]string{"Env": "x"}}, []string{"labels"}},
		{"unknown block field", dfdriver.RepositoryConfig{GitRemoteSettings: json.RawMessage(`{"uri":"x"}`)}, nil},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := tc.cfg
			cfg.Project, cfg.Location, cfg.ID = "proj", "us-central1", "repo1"

			if _, err := m.PatchRepository(ctx, &cfg, tc.mask); !cerrors.IsInvalidArgument(err) {
				t.Fatalf("want InvalidArgument, got %v", err)
			}
		})
	}

	// A refused patch changes nothing.
	got, err := m.GetRepository(ctx, "proj", "us-central1", "repo1")
	requireNoError(t, err)
	assertEqual(t, got.DisplayName, "My Repo")
	assertEqual(t, string(got.GitRemoteSettings), string(baseConfig().GitRemoteSettings))
}

func TestCreateRejected(t *testing.T) {
	const secret = "projects/p/secrets/s/versions/1"

	git := func(body string) func(*dfdriver.RepositoryConfig) {
		return func(c *dfdriver.RepositoryConfig) { c.GitRemoteSettings = json.RawMessage(body) }
	}

	tests := []struct {
		name string
		edit func(*dfdriver.RepositoryConfig)
	}{
		{"slash in id", func(c *dfdriver.RepositoryConfig) { c.ID = "a/b" }},
		{"colon in id", func(c *dfdriver.RepositoryConfig) { c.ID = "a:b" }},
		{"git not an object", git(`"x"`)},
		{"git without url", git(`{"defaultBranch":"main"}`)},
		{"git url not a string", git(`{"url":1}`)},
		{"git token", git(`{"url":"u","authenticationTokenSecretVersion":"token"}`)},
		{"ssh without host key", git(`{"url":"u","sshAuthenticationConfig":{"userPrivateKeySecretVersion":"` + secret + `"}}`)},
		{"ssh key secret", git(`{"url":"u","sshAuthenticationConfig":{"userPrivateKeySecretVersion":"k","hostPublicKey":"h"}}`)},
		{"npmrc", func(c *dfdriver.RepositoryConfig) { c.NpmrcEnvironmentVariablesSecretVersion = "npmrc" }},
		{"kms", func(c *dfdriver.RepositoryConfig) { c.KmsKeyName = "key" }},
		{"folder", func(c *dfdriver.RepositoryConfig) { c.ContainingFolder = "folder" }},
		{"overrides type", func(c *dfdriver.RepositoryConfig) { c.WorkspaceCompilationOverrides = json.RawMessage(`[]`) }},
		{"end user auth field", func(c *dfdriver.RepositoryConfig) { c.EndUserAuthConfig = json.RawMessage(`{"x":1}`) }},
		{"label key", func(c *dfdriver.RepositoryConfig) { c.Labels = map[string]string{"1a": "x"} }},
		{"label value", func(c *dfdriver.RepositoryConfig) { c.Labels = map[string]string{"a": "A B"} }},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := baseConfig()
			tc.edit(cfg)

			if _, err := newMock().CreateRepository(context.Background(), cfg); !cerrors.IsInvalidArgument(err) {
				t.Fatalf("want InvalidArgument, got %v", err)
			}
		})
	}
}

// TestCreateNullBlockAndOutputFields checks that a null block is unset, that
// the fixed and output only fields read back and that a full update keeps them.
func TestCreateNullBlockAndOutputFields(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	cfg := baseConfig()
	cfg.GitRemoteSettings = json.RawMessage(`null`)
	cfg.KmsKeyName = "projects/p/locations/l/keyRings/r/cryptoKeys/k"
	cfg.ContainingFolder = "projects/p/locations/l/teamFolders/f"
	cfg.EndUserAuthConfig = json.RawMessage(`{"oauth_config":{"additional_oauth_scopes":["s"]}}`)

	got, err := m.CreateRepository(ctx, cfg)
	requireNoError(t, err)

	if got.GitRemoteSettings != nil || got.EffectiveDefaultBranch != "" {
		t.Fatalf("null block = %s, %q", got.GitRemoteSettings, got.EffectiveDefaultBranch)
	}

	got, err = m.PatchRepository(ctx, &dfdriver.RepositoryConfig{
		Project: "proj", Location: "us-central1", ID: "repo1",
		GitRemoteSettings: json.RawMessage(`{"url":"u"}`), EndUserAuthConfig: got.EndUserAuthConfig,
	}, nil)
	requireNoError(t, err)

	assertEqual(t, got.EffectiveDefaultBranch, "main")
	assertEqual(t, got.KmsKeyName, cfg.KmsKeyName)
	assertEqual(t, got.KMSKeyVersionName, cfg.KmsKeyName+"/cryptoKeyVersions/1")
	assertEqual(t, got.ContainingFolder, cfg.ContainingFolder)
	assertEqual(t, string(got.EndUserAuthConfig), `{"oauthConfig":{"additionalOauthScopes":["s"]}}`)
}

func TestListRepositoriesPage(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	for _, id := range []string{"b", "c", "a"} {
		cfg := baseConfig()
		cfg.ID = id
		_, err := m.CreateRepository(ctx, cfg)
		requireNoError(t, err)
	}

	q := &dfdriver.ListQuery{PageSize: 2, OrderBy: "name desc"}
	page, next, err := m.ListRepositoriesPage(ctx, "proj", "us-central1", q)
	requireNoError(t, err)

	if len(page) != 2 || page[0].ID != "c" || page[1].ID != "b" || next == "" {
		t.Fatalf("first page = %+v, %q", page, next)
	}

	q.PageToken = next
	page, next, err = m.ListRepositoriesPage(ctx, "proj", "us-central1", q)
	requireNoError(t, err)

	if len(page) != 1 || page[0].ID != "a" || next != "" {
		t.Fatalf("last page = %+v, %q", page, next)
	}

	for _, bad := range []dfdriver.ListQuery{{PageSize: -1}, {OrderBy: "createTime"}, {PageToken: "!"}} {
		if _, _, err := m.ListRepositoriesPage(ctx, "proj", "us-central1", &bad); !cerrors.IsInvalidArgument(err) {
			t.Errorf("%+v = %v, want InvalidArgument", bad, err)
		}
	}
}
