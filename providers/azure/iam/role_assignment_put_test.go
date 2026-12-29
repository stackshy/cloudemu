package iam

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	putTestID    = "0f0f0f0f-0000-0000-0000-000000000001"
	putTestRole  = "/providers/Microsoft.Authorization/roleDefinitions/acdd72a7-3385-48ef-bd42-f606fba81ae7"
	putTestScope = "/subscriptions/s1/resourceGroups/rg1"
	putTestUser  = "aaaaaaaa-0000-0000-0000-000000000001"
)

func putTestConfig() driver.RoleAssignmentConfig {
	return driver.RoleAssignmentConfig{ID: putTestID, RoleDefinitionID: putTestRole, PrincipalID: putTestUser, Scope: putTestScope}
}

func TestPutRoleAssignmentCreateThenUpdate(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	cfg := putTestConfig()
	cfg.Condition = "@Resource[x] StringEquals 'y'"

	info, created, err := m.PutRoleAssignment(ctx, &cfg)
	require.NoError(t, err)
	assert.True(t, created)
	assert.Equal(t, "User", info.PrincipalType)
	assert.Equal(t, "2.0", info.ConditionVersion)

	cfg.Description = "now described"
	cfg.Condition = ""
	cfg.PrincipalType = "ServicePrincipal"

	info, created, err = m.PutRoleAssignment(ctx, &cfg)
	require.NoError(t, err)
	assert.False(t, created)
	assert.Equal(t, "now described", info.Description)
	assert.Equal(t, "ServicePrincipal", info.PrincipalType)
	assert.Empty(t, info.Condition)
}

func TestPutRoleAssignmentRules(t *testing.T) {
	ctx := context.Background()

	tests := []struct {
		name   string
		mutate func(*driver.RoleAssignmentConfig)
		code   cerrors.Code
	}{
		{"id must be a GUID", func(c *driver.RoleAssignmentConfig) { c.ID = "ra1" }, cerrors.InvalidArgument},
		{"principal cannot change", func(c *driver.RoleAssignmentConfig) { c.PrincipalID = "bbbbbbbb-0000-0000-0000-000000000002" },
			cerrors.FailedPrecondition},
		{"scope cannot change", func(c *driver.RoleAssignmentConfig) { c.Scope = "/subscriptions/s1" }, cerrors.FailedPrecondition},
		{"same binding under a new id", func(c *driver.RoleAssignmentConfig) { c.ID = "0f0f0f0f-0000-0000-0000-000000000002" },
			cerrors.AlreadyExists},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMock()

			base := putTestConfig()

			_, _, err := m.PutRoleAssignment(ctx, &base)
			require.NoError(t, err)

			cfg := putTestConfig()
			tc.mutate(&cfg)

			_, _, err = m.PutRoleAssignment(ctx, &cfg)
			assert.Equal(t, tc.code, cerrors.GetCode(err))
		})
	}
}

func TestSnapshotRoundTripRoleAssignmentCondition(t *testing.T) {
	ctx := context.Background()
	src := newTestMock()

	cfg := putTestConfig()
	cfg.Condition = "@Resource[x] StringEquals 'y'"
	cfg.DelegatedManagedIdentityResourceID = "/subscriptions/s1/resourceGroups/rg1/providers/Microsoft.ManagedIdentity/userAssignedIdentities/id1"

	_, _, err := src.PutRoleAssignment(ctx, &cfg)
	require.NoError(t, err)

	raw, err := snapshottest.Take(ctx, src, snapshot.Options{})
	require.NoError(t, err)

	dst := newTestMock()
	require.NoError(t, dst.Restore(ctx, raw))

	got, err := dst.GetRoleAssignment(ctx, putTestID)
	require.NoError(t, err)
	assert.Equal(t, cfg.Condition, got.Condition)
	assert.Equal(t, "2.0", got.ConditionVersion)
	assert.Equal(t, cfg.DelegatedManagedIdentityResourceID, got.DelegatedManagedIdentityResourceID)
}

func TestIsGUID(t *testing.T) {
	assert.True(t, driver.IsGUID("8E3AF657-a8ff-443c-a75c-2fe8c4bcb635"))
	assert.False(t, driver.IsGUID("8e3af657a8ff443ca75c2fe8c4bcb635"))
	assert.False(t, driver.IsGUID("8e3af657-a8ff-443c-a75c-2fe8c4bcb63g"))
	assert.False(t, driver.IsGUID(""))
}

func TestCreateRoleAssignmentKeepsCreateOnlySemantics(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	cfg := putTestConfig()
	cfg.ID = "legacy-name"

	info, err := m.CreateRoleAssignment(ctx, cfg)
	require.NoError(t, err)
	assert.Equal(t, "legacy-name", info.ID)

	_, err = m.CreateRoleAssignment(ctx, cfg)
	assert.True(t, cerrors.IsAlreadyExists(err), "same id again: %v", err)

	cfg.ID = ""
	_, err = m.CreateRoleAssignment(ctx, cfg)
	assert.True(t, cerrors.IsInvalidArgument(err))
}

func TestPutRoleAssignmentRequiredFields(t *testing.T) {
	m := newTestMock()

	cfg := putTestConfig()
	cfg.RoleDefinitionID = ""
	_, _, err := m.PutRoleAssignment(context.Background(), &cfg)
	assert.True(t, cerrors.IsInvalidArgument(err))

	cfg = putTestConfig()
	cfg.PrincipalID = ""
	_, _, err = m.PutRoleAssignment(context.Background(), &cfg)
	assert.True(t, cerrors.IsInvalidArgument(err))
}

func TestRoleAssignmentStoreLifecycle(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	seed := []driver.RoleAssignmentConfig{
		{ID: "0f0f0f0f-0000-0000-0000-00000000000a", RoleDefinitionID: putTestRole, PrincipalID: putTestUser, Scope: putTestScope},
		{ID: "0f0f0f0f-0000-0000-0000-00000000000b", RoleDefinitionID: putTestRole, PrincipalID: putTestUser,
			Scope: putTestScope + "/providers/Microsoft.KeyVault/vaults/kv"},
		{ID: "0f0f0f0f-0000-0000-0000-00000000000c", RoleDefinitionID: "/providers/x/roleDefinitions/8e3af657-a8ff-443c-a75c-2fe8c4bcb635",
			PrincipalID: putTestUser, Scope: "//subscriptions/s1/"},
	}

	for i := range seed {
		_, _, err := m.PutRoleAssignment(ctx, &seed[i])
		require.NoError(t, err)
	}

	got, err := m.GetRoleAssignment(ctx, seed[2].ID)
	require.NoError(t, err)
	assert.Equal(t, "/subscriptions/s1", got.Scope, "scope stored canonical")

	all, err := m.ListRoleAssignments(ctx)
	require.NoError(t, err)
	assert.Len(t, all, 3)
	assert.Equal(t, seed[0].ID, all[0].ID, "sorted by id")

	byRole, err := m.RoleAssignmentsForRoleDefinition(ctx, "acdd72a7-3385-48ef-bd42-f606fba81ae7")
	require.NoError(t, err)
	assert.Len(t, byRole, 2)

	require.NoError(t, m.Purge(ctx, scope.Scope{Subscription: "s1", ResourceGroup: "rg1"}))

	all, err = m.ListRoleAssignments(ctx)
	require.NoError(t, err)
	assert.Len(t, all, 1, "RG and resource assignments purged, subscription one kept")

	deleted, err := m.DeleteRoleAssignment(ctx, seed[2].ID)
	require.NoError(t, err)
	assert.Equal(t, seed[2].ID, deleted.ID)

	_, err = m.DeleteRoleAssignment(ctx, seed[2].ID)
	assert.True(t, cerrors.IsNotFound(err))

	_, err = m.GetRoleAssignment(ctx, seed[2].ID)
	assert.True(t, cerrors.IsNotFound(err))
}

func TestCanonicalScope(t *testing.T) {
	assert.Equal(t, "/", driver.CanonicalScope(""))
	assert.Equal(t, "/", driver.CanonicalScope("//"))
	assert.Equal(t, "/subscriptions/s1", driver.CanonicalScope("///subscriptions/s1/"))
}

func TestPutRoleAssignmentRefusals(t *testing.T) {
	put := func(mutate func(*driver.RoleAssignmentConfig)) func() error {
		return func() error {
			cfg := putTestConfig()
			mutate(&cfg)

			_, _, err := newTestMock().PutRoleAssignment(context.Background(), &cfg)

			return err
		}
	}

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{Name: "id is no GUID", Reason: "InvalidRoleAssignmentId", Message: "The role assignment ID 'ra1' is not valid. " +
			"The role assignment ID must be a GUID.", Call: put(func(c *driver.RoleAssignmentConfig) { c.ID = "ra1" })},
		{Name: "no role", Reason: "MissingProperty", Message: "properties.roleDefinitionId is required",
			Call: put(func(c *driver.RoleAssignmentConfig) { c.RoleDefinitionID = "" })},
		{Name: "no principal", Reason: "MissingProperty", Message: "properties.principalId is required",
			Call: put(func(c *driver.RoleAssignmentConfig) { c.PrincipalID = "" })},
	})
}

func TestRoleAssignmentIsFoundOnlyAtItsScope(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	cfg := putTestConfig()

	_, _, err := m.PutRoleAssignment(ctx, &cfg)
	require.NoError(t, err)

	got, err := m.GetRoleAssignment(ctx, putTestID)
	require.NoError(t, err)
	assert.Equal(t, putTestUser, got.PrincipalID)
	require.NoError(t, m.CheckRoleAssignmentScope(got, putTestScope))

	_, err = m.GetRoleAssignment(ctx, "ghost")
	assert.Equal(t, "RoleAssignmentNotFound", cerrors.ReasonOf(err))

	err = m.CheckRoleAssignmentScope(got, "/subscriptions/s1")
	assert.Equal(t, "RoleAssignmentNotFound", cerrors.ReasonOf(err))
	assert.Equal(t, "The role assignment '"+putTestID+"' is not found.", cerrors.Message(err))
}

func TestDenyAssignmentsAreEmpty(t *testing.T) {
	m := newTestMock()

	list, err := m.ListDenyAssignments(context.Background())
	require.NoError(t, err)
	assert.Empty(t, list)

	_, err = m.GetDenyAssignment(context.Background(), "d1")
	assert.True(t, cerrors.IsNotFound(err))
	assert.Equal(t, "DenyAssignmentNotFound", cerrors.ReasonOf(err))
}
