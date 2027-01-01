package iam

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

func TestRefusedAccounts(t *testing.T) {
	m := newTestMock()
	long := strings.Repeat("a", 257)

	for name, tc := range map[string]struct {
		id   string
		tags map[string]string
		want string
	}{
		"no id":        {"", nil, "accountId is required"},
		"short id":     {"abc", nil, "Invalid service account ID 'abc'"},
		"upper case":   {"Refused", nil, "Invalid service account ID 'Refused'"},
		"display name": {"refused", map[string]string{driver.GCPDisplayNameTag: long}, "displayName must be at most 100"},
		"description":  {"refused", map[string]string{driver.GCPDescriptionTag: long}, "description must be at most 256"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := m.CreateUser(t.Context(), driver.UserConfig{Name: tc.id + "@p.iam.gserviceaccount.com", Path: "p", Tags: tc.tags})
			require.ErrorContains(t, err, tc.want)
			assert.True(t, cerrors.IsInvalidArgument(err))
		})
	}

	_, err := m.PatchServiceAccount(t.Context(), "missing", map[string]string{driver.GCPDisplayNameTag: long})
	assert.True(t, cerrors.IsInvalidArgument(err), "patch: %v", err)
}

func TestRefusedRoles(t *testing.T) {
	m := newTestMock()

	_, err := m.CreateRole(t.Context(), driver.RoleConfig{Name: "a-b", Path: "p"})
	require.ErrorContains(t, err, "Invalid role_id 'a-b'")

	_, err = m.CreateRole(t.Context(), driver.RoleConfig{Name: "live", Path: "p"})
	require.NoError(t, err)

	many := make([]string, 3001)
	for i := range many {
		many[i] = "storage.buckets.get"
	}

	for name, tc := range map[string]struct {
		def  map[string]any
		want string
	}{
		"permission":  {map[string]any{"includedPermissions": []string{"bad"}}, "Permission bad is not valid."},
		"permissions": {map[string]any{"includedPermissions": many}, "at most 3000 permissions"},
		"stage":       {map[string]any{"stage": "BAD"}, "Invalid value for stage: BAD"},
		"title":       {map[string]any{"title": strings.Repeat("a", 101)}, "title must be at most 100"},
		"description": {map[string]any{"description": strings.Repeat("a", 301)}, "description must be at most 300"},
	} {
		t.Run(name, func(t *testing.T) {
			doc, err := json.Marshal(tc.def)
			require.NoError(t, err)

			_, err = m.CreateRole(t.Context(), driver.RoleConfig{Name: "refused", Path: "p", AssumeRolePolicyDoc: string(doc)})
			require.ErrorContains(t, err, tc.want)

			_, err = m.PatchRole(t.Context(), "live", 0, string(doc))
			require.ErrorContains(t, err, tc.want)
		})
	}
}

func TestGoogleManagedKeyIsKept(t *testing.T) {
	m := newTestMock()

	_, err := m.CreateUser(t.Context(), driver.UserConfig{Name: "sa"})
	require.NoError(t, err)

	key, err := m.EnsureSystemManagedKey(t.Context(), "sa", "k", systemKeyMarker)
	require.NoError(t, err)

	assert.True(t, cerrors.IsFailedPrecondition(m.DeleteAccessKey(t.Context(), "sa", key.AccessKeyID)))
	require.ErrorContains(t, m.DeleteAccessKey(t.Context(), "none", "k"), `service account "none" not found`)
}

// A role made by the portable API is not a custom role of a project, also when
// its path is "/", as code written for AWS sends it.
func TestPortableRoleName(t *testing.T) {
	for _, path := range []string{"", "/"} {
		_, err := newTestMock().CreateRole(t.Context(), driver.RoleConfig{Name: "app-role", Path: path, AssumeRolePolicyDoc: "{}"})
		require.NoError(t, err, "path %q", path)
	}

	_, err := newTestMock().CreateRole(t.Context(), driver.RoleConfig{Name: "app-role", Path: "projects/p", AssumeRolePolicyDoc: "{}"})
	require.ErrorContains(t, err, "Invalid role_id 'app-role'")
}

// requireInvalid fails unless err is InvalidArgument with exactly message want.
func requireInvalid(t *testing.T, err error, want string) {
	t.Helper()

	if !cerrors.IsInvalidArgument(err) || cerrors.Message(err) != want {
		t.Errorf("error = %v, want InvalidArgument %q", err, want)
	}
}

func TestCheckParent(t *testing.T) {
	m, _ := newLifecycleMock()

	for _, parent := range []string{
		"projects/demo", "projects/my-project-1", "projects/123456", "projects/" + strings.Repeat("a", maxProjectIDLen),
		"projects/example.com:my-project", "organizations/123456",
	} {
		if err := m.CheckParent(context.Background(), parent); err != nil {
			t.Errorf("CheckParent(%q) = %v, want nil", parent, err)
		}
	}

	for _, project := range []string{
		"", "-", "Demo", "1demo", "demo-", "demo_1", strings.Repeat("a", maxProjectIDLen+1),
		"example.com:", "example.com:123", "organizations:123",
	} {
		requireInvalid(t, m.CheckParent(context.Background(), "projects/"+project), "Invalid project ID '"+project+"' in parent 'projects/"+project+
			"': it must be at most 30 lowercase letters, digits and hyphens, start with a letter and not end with a hyphen.")
	}

	for _, parent := range []string{"", "demo", "my-project-1", "123456", "folders/123"} {
		requireInvalid(t, m.CheckParent(context.Background(), parent),
			"Invalid parent '"+parent+"': it must be 'projects/{project}' or 'organizations/{organization}'.")
	}

	for _, org := range []string{"", "acme", "12a"} {
		requireInvalid(t, m.CheckParent(context.Background(), "organizations/"+org),
			"Invalid organization ID '"+org+"' in parent 'organizations/"+org+"': it must be numeric.")
	}
}

func TestCheckTestedPermissions(t *testing.T) {
	m, _ := newLifecycleMock()

	for _, perms := range [][]string{nil, {"iam.serviceAccounts.get", "storage.objects.get"}} {
		if err := m.CheckTestedPermissions(context.Background(), perms); err != nil {
			t.Errorf("CheckTestedPermissions(%v) = %v, want nil", perms, err)
		}
	}

	for _, p := range []string{"*", "storage.*", "storage.*.get"} {
		requireInvalid(t, m.CheckTestedPermissions(context.Background(), []string{"iam.serviceAccounts.get", p}),
			"Permission "+p+" is not valid: permissions with wildcards are not allowed.")
	}
}

// A role of a project cannot hold what only works above a project, also when a
// Go program creates or changes it.
func TestRolePermissionsFollowTheParent(t *testing.T) {
	const read = "storage.objects.get"

	m := newTestMock()
	ctx := t.Context()

	doc := func(perm string) string {
		return `{"includedPermissions":["` + read + `","` + perm + `"]}`
	}

	_, err := m.CreateRole(ctx, driver.RoleConfig{Name: "live", Path: "demo", AssumeRolePolicyDoc: doc(read)})
	require.NoError(t, err)

	for _, perm := range []string{
		"resourcemanager.organizations.get", "resourcemanager.folders.get", "billing.accounts.create",
		"accesscontextmanager.policies.create", "storage.objects.nope", "",
	} {
		name := perm
		if name == "" {
			name = `""`
		}

		want := "Permission " + name + " is not valid."

		_, err = m.CreateRole(ctx, driver.RoleConfig{Name: "refused", Path: "demo", AssumeRolePolicyDoc: doc(perm)})
		requireInvalid(t, err, want)

		_, err = m.PatchRole(ctx, "live", 0, doc(perm))
		requireInvalid(t, err, want)

		_, err = m.UpdateRole(ctx, "live", doc(perm))
		requireInvalid(t, err, want)
	}

	_, err = m.CreateRole(ctx, driver.RoleConfig{
		Name: "orgrole", Path: driver.GCPOrgScopePrefix + "123",
		AssumeRolePolicyDoc: doc("resourcemanager.organizations.get"),
	})
	require.NoError(t, err)
}

// CreateRole and CreateUser refuse an invalid parent themselves.
func TestCreateRefusesInvalidParent(t *testing.T) {
	m := newTestMock()

	for _, path := range []string{"Bad_Project", "-", "*", driver.GCPOrgScopePrefix + "acme"} {
		_, err := m.CreateRole(t.Context(), driver.RoleConfig{Name: "reader", Path: path})
		assert.True(t, cerrors.IsInvalidArgument(err), "role in %q: %v", path, err)
	}

	for project, domain := range map[string]string{
		"Bad_Project": "Bad_Project", "-": "-", "example.com:Bad": "Bad.example.com",
	} {
		_, err := m.CreateUser(t.Context(), driver.UserConfig{Name: "builder@" + domain + ".iam.gserviceaccount.com", Path: project})
		require.ErrorContains(t, err, "Invalid project ID", "account in %q", project)
	}

	_, err := m.CreateUser(t.Context(), driver.UserConfig{
		Name: "builder@my-project.example.com.iam.gserviceaccount.com", Path: "example.com:my-project",
	})
	require.NoError(t, err)
}
