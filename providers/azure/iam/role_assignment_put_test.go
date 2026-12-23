package iam

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

const (
	putTestID    = "0f0f0f0f-0000-0000-0000-000000000001"
	putTestRole  = "/providers/Microsoft.Authorization/roleDefinitions/acdd72a7-3385-48ef-bd42-f606fba81ae7"
	putTestScope = "/subscriptions/s1/resourceGroups/rg1"
	putTestUser  = "aaaaaaaa-0000-0000-0000-000000000001"
)

func putTestConfig() RoleAssignmentConfig {
	return RoleAssignmentConfig{ID: putTestID, RoleDefinitionID: putTestRole, PrincipalID: putTestUser, Scope: putTestScope}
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
		mutate func(*RoleAssignmentConfig)
		code   cerrors.Code
	}{
		{"id must be a GUID", func(c *RoleAssignmentConfig) { c.ID = "ra1" }, cerrors.InvalidArgument},
		{"principal cannot change", func(c *RoleAssignmentConfig) { c.PrincipalID = "bbbbbbbb-0000-0000-0000-000000000002" },
			cerrors.FailedPrecondition},
		{"scope cannot change", func(c *RoleAssignmentConfig) { c.Scope = "/subscriptions/s1" }, cerrors.FailedPrecondition},
		{"same binding under a new id", func(c *RoleAssignmentConfig) { c.ID = "0f0f0f0f-0000-0000-0000-000000000002" },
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

	raw, err := src.Snapshot(ctx, false)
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
	assert.True(t, IsGUID("8E3AF657-a8ff-443c-a75c-2fe8c4bcb635"))
	assert.False(t, IsGUID("8e3af657a8ff443ca75c2fe8c4bcb635"))
	assert.False(t, IsGUID("8e3af657-a8ff-443c-a75c-2fe8c4bcb63g"))
	assert.False(t, IsGUID(""))
}
