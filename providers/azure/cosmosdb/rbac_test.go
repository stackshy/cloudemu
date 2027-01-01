package cosmosdb

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

const (
	testAccountID = "/subscriptions/s1/resourceGroups/rg1/providers/Microsoft.DocumentDB/databaseAccounts/acc1"
	testRoleID    = "11111111-1111-1111-1111-111111111111"
	testPrincipal = "22222222-2222-2222-2222-222222222222"
)

func customRole() *driver.CosmosRoleDefinition {
	return &driver.CosmosRoleDefinition{
		ID:               testRoleID,
		RoleName:         "reader",
		AssignableScopes: []string{testAccountID + "/dbs/db1"},
		Permissions:      []driver.CosmosRolePermission{{DataActions: []string{"Microsoft.DocumentDB/databaseAccounts/readMetadata"}}},
	}
}

func TestRoleDefinitionLifecycle(t *testing.T) {
	s := newTestMock().Meta()

	got, created, err := s.PutRoleDefinition("acc1", testAccountID, customRole())
	require.NoError(t, err)
	assert.True(t, created)
	assert.Equal(t, RoleTypeCustom, got.Type)

	upd := customRole()
	upd.RoleName = "renamed"
	_, created, err = s.PutRoleDefinition("acc1", testAccountID, upd)
	require.NoError(t, err)
	assert.False(t, created)

	list := s.ListRoleDefinitions("acc1", testAccountID)
	require.Len(t, list, 3)
	assert.Equal(t, builtInDataReaderID, list[0].ID)
	assert.Equal(t, RoleTypeBuiltIn, list[1].Type)
	assert.Equal(t, "renamed", list[2].RoleName)

	require.NoError(t, s.DeleteRoleDefinition("acc1", testAccountID, testRoleID))
	_, err = s.GetRoleDefinition("acc1", testAccountID, testRoleID)
	assert.True(t, cerrors.IsNotFound(err))
}

func TestRoleDefinitionValidation(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*driver.CosmosRoleDefinition)
	}{
		{"bad id", func(d *driver.CosmosRoleDefinition) { d.ID = "not-a-guid" }},
		{"no name", func(d *driver.CosmosRoleDefinition) { d.RoleName = "" }},
		{"built-in type", func(d *driver.CosmosRoleDefinition) { d.Type = RoleTypeBuiltIn }},
		{"no scopes", func(d *driver.CosmosRoleDefinition) { d.AssignableScopes = nil }},
		{"foreign scope", func(d *driver.CosmosRoleDefinition) {
			d.AssignableScopes = []string{"/subscriptions/s1/resourceGroups/rg1"}
		}},
		{"no permissions", func(d *driver.CosmosRoleDefinition) { d.Permissions = nil }},
		{"empty data actions", func(d *driver.CosmosRoleDefinition) { d.Permissions = []driver.CosmosRolePermission{{}} }},
		{"overwrite built-in", func(d *driver.CosmosRoleDefinition) { d.ID = builtInDataContributorID }},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d := customRole()
			tc.mutate(d)

			_, _, err := newTestMock().Meta().PutRoleDefinition("acc1", testAccountID, d)
			assert.True(t, cerrors.IsInvalidArgument(err), "got %v", err)
		})
	}

	err := newTestMock().Meta().DeleteRoleDefinition("acc1", testAccountID, builtInDataReaderID)
	assert.True(t, cerrors.IsInvalidArgument(err))
}

func TestRoleDefinitionRelativeScope(t *testing.T) {
	d := customRole()
	d.AssignableScopes = []string{"/"}

	_, _, err := newTestMock().Meta().PutRoleDefinition("acc1", testAccountID, d)
	require.NoError(t, err)
}

func TestRoleAssignmentLifecycle(t *testing.T) {
	s := newTestMock().Meta()
	_, _, err := s.PutRoleDefinition("acc1", testAccountID, customRole())
	require.NoError(t, err)

	ra := &driver.CosmosRoleAssignment{
		ID:               "33333333-3333-3333-3333-333333333333",
		RoleDefinitionID: testAccountID + "/sqlRoleDefinitions/" + testRoleID,
		Scope:            testAccountID + "/dbs/db1/colls/c1",
		PrincipalID:      testPrincipal,
	}

	_, created, err := s.PutRoleAssignment("acc1", testAccountID, ra)
	require.NoError(t, err)
	assert.True(t, created)
	assert.Len(t, s.ListRoleAssignments("acc1"), 1)

	builtIn := *ra
	builtIn.ID = "44444444-4444-4444-4444-444444444444"
	builtIn.RoleDefinitionID = testAccountID + "/sqlRoleDefinitions/" + builtInDataContributorID
	builtIn.Scope = testAccountID
	_, _, err = s.PutRoleAssignment("acc1", testAccountID, &builtIn)
	require.NoError(t, err)

	require.NoError(t, s.DeleteRoleAssignment("acc1", ra.ID))
	_, err = s.GetRoleAssignment("acc1", ra.ID)
	assert.True(t, cerrors.IsNotFound(err))

	s.PurgeAccount("acc1")
	assert.Empty(t, s.ListRoleAssignments("acc1"))
	assert.Len(t, s.ListRoleDefinitions("acc1", testAccountID), 2)
}

func TestRoleAssignmentValidation(t *testing.T) {
	s := newTestMock().Meta()
	_, _, err := s.PutRoleDefinition("acc1", testAccountID, customRole())
	require.NoError(t, err)

	valid := driver.CosmosRoleAssignment{
		ID:               "33333333-3333-3333-3333-333333333333",
		RoleDefinitionID: testAccountID + "/sqlRoleDefinitions/" + testRoleID,
		Scope:            testAccountID + "/dbs/db1",
		PrincipalID:      testPrincipal,
	}

	tests := []struct {
		name   string
		mutate func(*driver.CosmosRoleAssignment)
	}{
		{"bad id", func(a *driver.CosmosRoleAssignment) { a.ID = "x" }},
		{"bad principal", func(a *driver.CosmosRoleAssignment) { a.PrincipalID = "nobody" }},
		{"scope outside account", func(a *driver.CosmosRoleAssignment) { a.Scope = "/subscriptions/s1" }},
		{"scope outside role", func(a *driver.CosmosRoleAssignment) { a.Scope = testAccountID + "/dbs/db2" }},
		{"missing role", func(a *driver.CosmosRoleAssignment) {
			a.RoleDefinitionID = testAccountID + "/sqlRoleDefinitions/99999999-9999-9999-9999-999999999999"
		}},
		{"role of another account", func(a *driver.CosmosRoleAssignment) {
			a.RoleDefinitionID = "/subscriptions/s1/resourceGroups/rg1/providers/Microsoft.DocumentDB/" +
				"databaseAccounts/other/sqlRoleDefinitions/" + testRoleID
		}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a := valid
			tc.mutate(&a)

			_, _, perr := s.PutRoleAssignment("acc1", testAccountID, &a)
			assert.True(t, cerrors.IsInvalidArgument(perr), "got %v", perr)
		})
	}
}
