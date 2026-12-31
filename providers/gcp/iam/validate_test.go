package iam

import (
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
