package elasticache

import (
	"context"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cache/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testPassword = "abcdefghijklmnop12"

func mkUser(t *testing.T, m *Mock, id, name string) {
	t.Helper()

	_, err := m.CreateUser(context.Background(), &driver.UserConfig{
		ID: id, Name: name, Engine: "redis", AccessString: "on ~* +@all", NoPasswordNeeded: true,
	})
	require.NoError(t, err)
}

func TestDefaultUserSeeded(t *testing.T) {
	m, _ := newTestMock()

	users, err := m.DescribeUsers(context.Background(), "", "")
	require.NoError(t, err)
	require.Len(t, users, 1)
	assert.Equal(t, "default", users[0].ID)
	assert.Equal(t, "no-password", users[0].AuthType)

	_, err = m.DeleteUser(context.Background(), "default")
	assert.Equal(t, driver.FaultInvalidParameterValue, cerrors.ReasonOf(err))
}

func TestCreateUserValidation(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	ok := driver.UserConfig{ID: "u1", Name: "n", Engine: "redis", AccessString: "on ~* +@all", NoPasswordNeeded: true}

	tests := []struct {
		name string
		mod  func(*driver.UserConfig)
		code string
	}{
		{"bad engine", func(c *driver.UserConfig) { c.Engine = "mysql" }, driver.FaultInvalidParameterValue},
		{"bad id", func(c *driver.UserConfig) { c.ID = "1bad" }, driver.FaultInvalidParameterValue},
		{"double hyphen", func(c *driver.UserConfig) { c.ID = "a--b" }, driver.FaultInvalidParameterValue},
		{"no name", func(c *driver.UserConfig) { c.Name = "" }, driver.FaultInvalidParameterValue},
		{"bad access", func(c *driver.UserConfig) { c.AccessString = "bogus" }, driver.FaultInvalidParameterValue},
		{"blank access", func(c *driver.UserConfig) { c.AccessString = " " }, driver.FaultInvalidParameterValue},
		{"no auth", func(c *driver.UserConfig) { c.NoPasswordNeeded = false }, driver.FaultInvalidParameterCombination},
		{"both auth", func(c *driver.UserConfig) { c.Passwords = []string{testPassword} }, driver.FaultInvalidParameterCombination},
		{"short password", func(c *driver.UserConfig) { c.NoPasswordNeeded, c.Passwords = false, []string{"short"} }, driver.FaultInvalidParameterValue},
		{"three passwords", func(c *driver.UserConfig) {
			c.NoPasswordNeeded, c.Passwords = false, []string{testPassword, testPassword + "a", testPassword + "b"}
		}, driver.FaultInvalidParameterValue},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := ok
			tt.mod(&cfg)
			_, err := m.CreateUser(ctx, &cfg)
			assert.Equal(t, tt.code, cerrors.ReasonOf(err))
		})
	}

	mkUser(t, m, "U1", "n")

	_, err := m.CreateUser(ctx, &ok)
	assert.Equal(t, driver.FaultUserAlreadyExists, cerrors.ReasonOf(err))

	u, err := m.DescribeUsers(ctx, "u1", "")
	require.NoError(t, err)
	assert.Equal(t, "u1", u[0].ID)

	_, err = m.DescribeUsers(ctx, "zz", "")
	assert.Equal(t, driver.FaultUserNotFound, cerrors.ReasonOf(err))
}

func TestModifyUser(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	mkUser(t, m, "u1", "n")

	acc, app := "on ~a:* +get", "+set"

	u, err := m.ModifyUser(ctx, &driver.UserChange{ID: "u1", AccessString: &acc})
	require.NoError(t, err)
	assert.Equal(t, acc, u.AccessString)

	u, err = m.ModifyUser(ctx, &driver.UserChange{ID: "u1", AppendAccessString: &app})
	require.NoError(t, err)
	assert.Equal(t, acc+" +set", u.AccessString)

	u, err = m.ModifyUser(ctx, &driver.UserChange{ID: "u1", Passwords: []string{testPassword}})
	require.NoError(t, err)
	assert.Equal(t, "password", u.AuthType)
	assert.Equal(t, 1, u.PasswordCount)

	yes := true
	u, err = m.ModifyUser(ctx, &driver.UserChange{ID: "u1", NoPasswordNeeded: &yes})
	require.NoError(t, err)
	assert.Equal(t, "no-password", u.AuthType)

	_, err = m.ModifyUser(ctx, &driver.UserChange{ID: "u1", AccessString: &acc, AppendAccessString: &app})
	assert.Equal(t, driver.FaultInvalidParameterCombination, cerrors.ReasonOf(err))

	_, err = m.ModifyUser(ctx, &driver.UserChange{ID: "u1"})
	assert.Equal(t, driver.FaultInvalidParameterCombination, cerrors.ReasonOf(err))

	_, err = m.ModifyUser(ctx, &driver.UserChange{ID: "nope", AccessString: &acc})
	assert.Equal(t, driver.FaultUserNotFound, cerrors.ReasonOf(err))

	_, err = m.ModifyUser(ctx, &driver.UserChange{ID: "u1", NoPasswordNeeded: &yes, Passwords: []string{testPassword}})
	assert.Equal(t, driver.FaultInvalidParameterCombination, cerrors.ReasonOf(err))
}

func TestUserGroups(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	mkUser(t, m, "dflt", "default")
	mkUser(t, m, "app", "app")
	mkUser(t, m, "app2", "app")

	_, err := m.CreateUserGroup(ctx, driver.UserGroupConfig{ID: "g", Engine: "redis", UserIDs: []string{"app"}})
	assert.Equal(t, driver.FaultDefaultUserRequired, cerrors.ReasonOf(err))

	_, err = m.CreateUserGroup(ctx, driver.UserGroupConfig{ID: "g", Engine: "redis", UserIDs: []string{"dflt", "ghost"}})
	assert.Equal(t, driver.FaultUserNotFound, cerrors.ReasonOf(err))

	_, err = m.CreateUserGroup(ctx, driver.UserGroupConfig{ID: "g", Engine: "redis", UserIDs: []string{"dflt", "app", "app2"}})
	assert.Equal(t, driver.FaultDuplicateUserName, cerrors.ReasonOf(err))

	_, err = m.CreateUserGroup(ctx, driver.UserGroupConfig{ID: "g", Engine: "nope", UserIDs: []string{"dflt"}})
	assert.Equal(t, driver.FaultInvalidParameterValue, cerrors.ReasonOf(err))

	g, err := m.CreateUserGroup(ctx, driver.UserGroupConfig{ID: "G", Engine: "redis", UserIDs: []string{"default", "app"}})
	require.NoError(t, err)
	assert.Equal(t, "g", g.ID)
	assert.Equal(t, "active", g.Status)

	_, err = m.CreateUserGroup(ctx, driver.UserGroupConfig{ID: "g", Engine: "redis", UserIDs: []string{"dflt"}})
	assert.Equal(t, driver.FaultUserGroupAlreadyExists, cerrors.ReasonOf(err))

	u, _ := m.DescribeUsers(ctx, "app", "")
	assert.Equal(t, []string{"g"}, u[0].UserGroupIDs)

	// Membership changes.
	g, err = m.ModifyUserGroup(ctx, driver.UserGroupChange{ID: "g", UserIDToAdd: []string{"dflt"}})
	assert.Equal(t, driver.FaultDuplicateUserName, cerrors.ReasonOf(err))
	assert.Nil(t, g)

	_, err = m.ModifyUserGroup(ctx, driver.UserGroupChange{ID: "g", UserIDToRem: []string{"default"}})
	assert.Equal(t, driver.FaultDefaultUserRequired, cerrors.ReasonOf(err))

	_, err = m.ModifyUserGroup(ctx, driver.UserGroupChange{ID: "g", UserIDToRem: []string{"app2"}})
	assert.Equal(t, driver.FaultInvalidParameterValue, cerrors.ReasonOf(err))

	_, err = m.ModifyUserGroup(ctx, driver.UserGroupChange{ID: "g"})
	assert.Equal(t, driver.FaultInvalidParameterCombination, cerrors.ReasonOf(err))

	_, err = m.ModifyUserGroup(ctx, driver.UserGroupChange{ID: "zz", UserIDToRem: []string{"app"}})
	assert.Equal(t, driver.FaultUserGroupNotFound, cerrors.ReasonOf(err))

	g, err = m.ModifyUserGroup(ctx, driver.UserGroupChange{ID: "g", UserIDToRem: []string{"app"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"default"}, g.UserIDs)

	// The default-named user cannot be deleted while it is a group member.
	_, err = m.DeleteUser(ctx, "dflt")
	assert.NoError(t, err, "dflt is not in the group")

	g, err = m.ModifyUserGroup(ctx, driver.UserGroupChange{ID: "g", UserIDToAdd: []string{"app2"}})
	require.NoError(t, err)
	assert.Len(t, g.UserIDs, 2)

	d, err := m.DeleteUser(ctx, "app2")
	require.NoError(t, err)
	assert.Equal(t, "deleting", d.Status)

	got, _ := m.DescribeUserGroups(ctx, "g")
	assert.Equal(t, []string{"default"}, got[0].UserIDs)
}

func TestDeleteDefaultNamedUserInGroup(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	mkUser(t, m, "dflt", "default")

	_, err := m.CreateUserGroup(ctx, driver.UserGroupConfig{ID: "g", Engine: "redis", UserIDs: []string{"dflt"}})
	require.NoError(t, err)

	_, err = m.DeleteUser(ctx, "dflt")
	assert.Equal(t, driver.FaultDefaultUserAssociated, cerrors.ReasonOf(err))
}

func TestUserGroupOnReplicationGroup(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	mkUser(t, m, "dflt", "default")

	_, err := m.CreateUserGroup(ctx, driver.UserGroupConfig{ID: "g", Engine: "redis", UserIDs: []string{"dflt"}})
	require.NoError(t, err)

	rg, err := m.CreateReplicationGroup(ctx, driver.ReplicationGroupConfig{
		ID: "rg", TransitEncryptionEnabled: true, UserGroupIDs: []string{"g"},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"g"}, rg.UserGroupIDs)

	groups, _ := m.DescribeUserGroups(ctx, "g")
	assert.Equal(t, []string{"rg"}, groups[0].ReplicationGroups)

	_, err = m.DeleteUserGroup(ctx, "g")
	assert.Equal(t, driver.FaultInvalidUserGroupState, cerrors.ReasonOf(err))

	rg, err = m.ModifyReplicationGroupUserGroups(ctx, "rg", nil, []string{"g"})
	require.NoError(t, err)
	assert.Empty(t, rg.UserGroupIDs)

	_, err = m.ModifyReplicationGroupUserGroups(ctx, "rg", nil, []string{"g"})
	assert.Equal(t, driver.FaultInvalidParameterValue, cerrors.ReasonOf(err))

	rg, err = m.ModifyReplicationGroupUserGroups(ctx, "rg", []string{"g"}, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"g"}, rg.UserGroupIDs)

	_, err = m.ModifyReplicationGroupUserGroups(ctx, "rg", []string{"zz"}, nil)
	assert.Equal(t, driver.FaultUserGroupNotFound, cerrors.ReasonOf(err))

	require.NoError(t, m.DeleteReplicationGroup(ctx, "rg", driver.DeleteReplicationGroupOptions{}))

	d, err := m.DeleteUserGroup(ctx, "g")
	require.NoError(t, err)
	assert.Equal(t, "deleting", d.Status)

	_, err = m.DeleteUserGroup(ctx, "g")
	assert.Equal(t, driver.FaultUserGroupNotFound, cerrors.ReasonOf(err))
}

func TestUserAndGroupTags(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	u, err := m.CreateUser(ctx, &driver.UserConfig{
		ID: "u", Name: "u", Engine: "redis", AccessString: "on ~* +@all", NoPasswordNeeded: true, Tags: map[string]string{"k": "v"},
	})
	require.NoError(t, err)

	tags, err := m.ListTags(ctx, u.ARN)
	require.NoError(t, err)
	assert.Equal(t, "v", tags["k"])

	require.NoError(t, m.AddTags(ctx, u.ARN, map[string]string{"a": "b"}))
	assert.Error(t, m.AddTags(ctx, strings.TrimSuffix(u.ARN, ":u")+":nope", map[string]string{"a": "b"}))
}

func TestUserAuthenticationModes(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	u, err := m.CreateUser(ctx, &driver.UserConfig{
		ID: "np", Name: "np", Engine: "redis", AccessString: "on ~* +@all", AuthType: "no-password-required",
	})
	require.NoError(t, err)
	assert.Equal(t, "no-password-required", u.AuthType)

	u, err = m.CreateUser(ctx, &driver.UserConfig{
		ID: "viaflag", Name: "x", Engine: "redis", AccessString: "on ~* +@all", NoPasswordNeeded: true,
	})
	require.NoError(t, err)
	assert.Equal(t, "no-password", u.AuthType)

	u, err = m.CreateUser(ctx, &driver.UserConfig{
		ID: "iamu", Name: "IAMU", Engine: "redis", AccessString: "on ~* +@all", AuthType: "iam",
	})
	require.NoError(t, err)
	assert.Equal(t, "iam", u.AuthType)

	_, err = m.CreateUser(ctx, &driver.UserConfig{
		ID: "iam2", Name: "other", Engine: "redis", AccessString: "on ~* +@all", AuthType: "iam",
	})
	assert.Equal(t, driver.FaultInvalidParameterCombination, cerrors.ReasonOf(err))

	_, err = m.CreateUser(ctx, &driver.UserConfig{
		ID: "mix", Name: "mix", Engine: "redis", AccessString: "on ~* +@all", AuthType: "no-password-required",
		Passwords: []string{testPassword},
	})
	assert.Equal(t, driver.FaultInvalidParameterCombination, cerrors.ReasonOf(err))

	u, err = m.ModifyUser(ctx, &driver.UserChange{ID: "viaflag", Passwords: []string{testPassword}})
	require.NoError(t, err)
	assert.Equal(t, "password", u.AuthType)

	u, err = m.ModifyUser(ctx, &driver.UserChange{ID: "viaflag", AuthType: "no-password-required"})
	require.NoError(t, err)
	assert.Equal(t, "no-password-required", u.AuthType)
	assert.Zero(t, u.PasswordCount)

	_, err = m.ModifyUser(ctx, &driver.UserChange{ID: "viaflag", AuthType: "iam"})
	assert.Equal(t, driver.FaultInvalidParameterCombination, cerrors.ReasonOf(err), "name differs from id")
}
