package iam

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

func TestInstanceProfileLifecycle(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	_, err := m.CreateRole(ctx, driver.RoleConfig{Name: "r1"})
	require.NoError(t, err)

	_, err = m.CreateInstanceProfile(ctx, driver.InstanceProfileConfig{Name: "ip1"})
	require.NoError(t, err)

	require.NoError(t, m.AddRoleToInstanceProfile(ctx, "ip1", "r1"))
	assert.True(t, cerrors.IsAlreadyExists(m.AddRoleToInstanceProfile(ctx, "ip1", "r1")))
	assert.True(t, cerrors.IsNotFound(m.AddRoleToInstanceProfile(ctx, "ip1", "nope")))
	assert.True(t, cerrors.IsNotFound(m.AddRoleToInstanceProfile(ctx, "nope", "r1")))

	got, err := m.GetInstanceProfile(ctx, "ip1")
	require.NoError(t, err)
	assert.Equal(t, "r1", got.RoleName)

	all, err := m.ListInstanceProfiles(ctx)
	require.NoError(t, err)
	assert.Len(t, all, 1)

	require.NoError(t, m.RemoveRoleFromInstanceProfile(ctx, "ip1", "r1"))
	assert.True(t, cerrors.IsNotFound(m.RemoveRoleFromInstanceProfile(ctx, "ip1", "r1")))
	assert.True(t, cerrors.IsNotFound(m.RemoveRoleFromInstanceProfile(ctx, "nope", "r1")))

	require.NoError(t, m.DeleteInstanceProfile(ctx, "ip1"))
	assert.True(t, cerrors.IsNotFound(m.DeleteInstanceProfile(ctx, "ip1")))

	_, err = m.GetInstanceProfile(ctx, "ip1")
	assert.True(t, cerrors.IsNotFound(err))
}
