package iam

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

const (
	roleDefTestID    = "c0c0c0c0-0000-0000-0000-000000000001"
	roleDefTestSub   = "/subscriptions/s1"
	roleDefTestGroup = "/subscriptions/s1/resourceGroups/rg1"
	readerRoleID     = "acdd72a7-3385-48ef-bd42-f606fba81ae7"
)

func roleDefConfig(id, scope, name string) *driver.AzureRoleDefinitionConfig {
	return &driver.AzureRoleDefinitionConfig{
		ID: id, Scope: scope, RoleName: name,
		Permissions: []driver.AzureRolePermission{{Actions: []string{"*/read"}, NotDataActions: []string{"x/y"}}},
	}
}

func requireReason(t *testing.T, err error, code cerrors.Code, reason string) {
	t.Helper()

	require.Error(t, err)
	assert.Equal(t, code, cerrors.GetCode(err), "%v", err)
	assert.Equal(t, reason, cerrors.ReasonOf(err), "%v", err)
}

// TestUpsertRoleDefinitionIsAtomic reads a role definition, and assigns it,
// while it is updated: no read misses it.
func TestUpsertRoleDefinitionIsAtomic(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	_, err := m.UpsertRoleDefinition(ctx, roleDefConfig(roleDefTestID, roleDefTestSub, "atomic"))
	require.NoError(t, err)

	const updates = 500

	stop := make(chan struct{})

	var wg sync.WaitGroup

	for reader := range 3 {
		wg.Add(1)

		go func() {
			defer wg.Done()

			for {
				select {
				case <-stop:
					return
				default:
				}

				if _, err := m.GetRoleDefinition(ctx, roleDefTestSub, roleDefTestID); err != nil {
					t.Errorf("reader %d: get during an update: %v", reader, err)
					return
				}

				list, err := m.ListRoleDefinitions(ctx, roleDefTestSub, driver.AzureRoleDefinitionFilter{RoleName: "atomic"})
				if err != nil || len(list) != 1 {
					t.Errorf("reader %d: list during an update = %d roles, %v", reader, len(list), err)
					return
				}
			}
		}()
	}

	for i := range updates {
		cfg := roleDefConfig(roleDefTestID, roleDefTestSub, "atomic")
		cfg.Description = fmt.Sprint(i)

		_, err := m.UpsertRoleDefinition(ctx, cfg)
		require.NoError(t, err)
	}

	close(stop)
	wg.Wait()
}

// TestRoleNameUniqueUnderConcurrentWrites: of many writers that ask for one
// name under different ids, exactly one gets it.
func TestRoleNameUniqueUnderConcurrentWrites(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	const writers = 16

	errs := make([]error, writers)

	var wg sync.WaitGroup

	for i := range writers {
		wg.Add(1)

		go func() {
			defer wg.Done()

			_, errs[i] = m.UpsertRoleDefinition(ctx, roleDefConfig(fmt.Sprintf("writer-%d", i), roleDefTestSub, "one name"))
		}()
	}

	wg.Wait()

	won := 0

	for _, err := range errs {
		if err == nil {
			won++
			continue
		}

		requireReason(t, err, cerrors.AlreadyExists, driver.AzureReasonRoleNameTaken)
	}

	assert.Equal(t, 1, won)
}

// TestRoleNameUniqueAcrossScopes: the tenant holds one role per name,
// compared case-insensitively, whatever scope each role is written at.
func TestRoleNameUniqueAcrossScopes(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	_, err := m.UpsertRoleDefinition(ctx, roleDefConfig(roleDefTestID, roleDefTestSub, "VM Operator"))
	require.NoError(t, err)

	const other = "c0c0c0c0-0000-0000-0000-000000000002"

	tests := []struct {
		name, id, scope, roleName string
		taken                     bool
	}{
		{"same name in another subscription", other, "/subscriptions/s2", "vm operator", true},
		{"same name in a resource group", other, roleDefTestGroup, "VM Operator", true},
		{"name of a built-in role", other, roleDefTestSub, "reader", true},
		{"own name again", roleDefTestID, roleDefTestSub, "VM Operator", false},
		{"another name", other, "/subscriptions/s2", "VM Operator 2", false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := m.UpsertRoleDefinition(ctx, roleDefConfig(tc.id, tc.scope, tc.roleName))
			if !tc.taken {
				require.NoError(t, err)
				return
			}

			requireReason(t, err, cerrors.AlreadyExists, driver.AzureReasonRoleNameTaken)
		})
	}
}

// TestBuiltInRoleReadOnly: a built-in role reads at any scope and refuses
// every write, whatever the case of its GUID.
func TestBuiltInRoleReadOnly(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	for _, id := range []string{readerRoleID, "ACDD72A7-3385-48EF-BD42-F606FBA81AE7"} {
		_, err := m.UpsertRoleDefinition(ctx, roleDefConfig(id, roleDefTestSub, "mine now"))
		requireReason(t, err, cerrors.FailedPrecondition, driver.AzureReasonRoleDefinitionBuiltIn)

		_, err = m.DeleteRoleDefinition(ctx, id)
		requireReason(t, err, cerrors.FailedPrecondition, driver.AzureReasonRoleDefinitionBuiltIn)

		got, err := m.GetRoleDefinition(ctx, roleDefTestGroup+"/", id)
		require.NoError(t, err)
		assert.Equal(t, readerRoleID, got.ID)
		assert.Equal(t, "Reader", got.RoleName)
		assert.Equal(t, "BuiltInRole", got.Type)
		assert.Equal(t, roleDefTestSub, got.Scope)
		assert.Equal(t, []string{"/"}, got.AssignableScopes)

		got.Permissions[0].Actions[0] = "changed by the caller"
	}

	again, err := m.GetRoleDefinition(ctx, roleDefTestSub, readerRoleID)
	require.NoError(t, err)
	assert.Equal(t, roleDefTestSub, again.Scope, "built-in role ID scope is the subscription at and below it")
	assert.Equal(t, []string{"*/read"}, again.Permissions[0].Actions, "the catalog is not shared with callers")

	root, err := m.GetRoleDefinition(ctx, "/", readerRoleID)
	require.NoError(t, err)
	assert.Equal(t, "/", root.Scope, "built-in role ID scope is the tenant root outside a subscription")

	mixedCase, err := m.GetRoleDefinition(ctx, "/SUBSCRIPTIONS/S1/resourceGroups/RG1", readerRoleID)
	require.NoError(t, err)
	assert.Equal(t, roleDefTestSub, mixedCase.Scope, "subscription prefix is case-normalized")
}

// TestRoleDefinitionTimesUseClock: both times come from the provider's clock
// with sub-second precision, and an update moves only updatedOn.
func TestRoleDefinitionTimesUseClock(t *testing.T) {
	ctx := context.Background()
	clk := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	m := New(config.NewOptions(config.WithClock(clk)))

	created, err := m.UpsertRoleDefinition(ctx, roleDefConfig(roleDefTestID, roleDefTestSub, "clocked"))
	require.NoError(t, err)
	assert.Equal(t, "2025-01-01T00:00:00Z", created.CreatedOn)
	assert.Equal(t, "2025-01-01T00:00:00Z", created.UpdatedOn)

	clk.Advance(1500 * time.Microsecond)

	updated, err := m.UpsertRoleDefinition(ctx, roleDefConfig(roleDefTestID, roleDefTestSub, "clocked"))
	require.NoError(t, err)
	assert.Equal(t, "2025-01-01T00:00:00Z", updated.CreatedOn)
	assert.Equal(t, "2025-01-01T00:00:00.0015Z", updated.UpdatedOn)

	raw, err := snapshottest.Take(ctx, m, snapshot.Options{})
	require.NoError(t, err)

	dst := newTestMock()
	require.NoError(t, dst.Restore(ctx, raw))

	restored, err := dst.GetRoleDefinition(ctx, roleDefTestSub, roleDefTestID)
	require.NoError(t, err)
	assert.Equal(t, updated, restored, "a restore keeps the definition and both times")
}

// TestUpsertRoleDefinitionKeepsTheRole: an update replaces the definition but
// not the role behind it, so its id and attached policies stay.
func TestUpsertRoleDefinitionKeepsTheRole(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	_, err := m.UpsertRoleDefinition(ctx, roleDefConfig(roleDefTestID, roleDefTestSub, "v1"))
	require.NoError(t, err)

	pol, err := m.CreatePolicy(ctx, driver.PolicyConfig{Name: "p", PolicyDocument: "{}"})
	require.NoError(t, err)
	require.NoError(t, m.AttachRolePolicy(ctx, roleDefTestID, pol.ARN))

	before, err := m.GetRole(ctx, roleDefTestID)
	require.NoError(t, err)

	upd, err := m.UpsertRoleDefinition(ctx, roleDefConfig(roleDefTestID, roleDefTestGroup, "v2"))
	require.NoError(t, err)
	assert.Equal(t, "v2", upd.RoleName)
	assert.Equal(t, roleDefTestGroup, upd.Scope)

	after, err := m.GetRole(ctx, roleDefTestID)
	require.NoError(t, err)
	assert.Equal(t, before.ID, after.ID)

	attached, err := m.ListAttachedRolePolicies(ctx, roleDefTestID)
	require.NoError(t, err)
	assert.Equal(t, []string{pol.ARN}, attached)
}

func TestUpsertRoleDefinitionAssignableScopes(t *testing.T) {
	ctx := context.Background()

	tests := []struct {
		name   string
		scopes []string
		ok     bool
	}{
		{"default is the scope it is written at", nil, true},
		{"subscription and group", []string{roleDefTestSub, roleDefTestGroup}, true},
		{"management group", []string{"/providers/Microsoft.Management/managementGroups/mg1"}, true},
		{"root", []string{"/"}, false},
		{"wildcard", []string{"/subscriptions/*"}, false},
		{"empty subscription", []string{roleDefTestSub, "/subscriptions/"}, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMock()

			cfg := roleDefConfig(roleDefTestID, roleDefTestSub, "scoped")
			cfg.AssignableScopes = tc.scopes

			def, err := m.UpsertRoleDefinition(ctx, cfg)
			if !tc.ok {
				requireReason(t, err, cerrors.PermissionDenied, driver.AzureReasonAssignableScopeInvalid)

				_, err = m.GetRoleDefinition(ctx, roleDefTestSub, roleDefTestID)
				assert.True(t, cerrors.IsNotFound(err), "a refused role is not stored")

				return
			}

			require.NoError(t, err)

			want := tc.scopes
			if want == nil {
				want = []string{roleDefTestSub}
			}

			assert.Equal(t, want, def.AssignableScopes)
			assert.Equal(t, "CustomRole", def.Type)
			assert.Equal(t, cfg.Permissions, def.Permissions)
		})
	}

	_, err := newTestMock().UpsertRoleDefinition(ctx, roleDefConfig("", roleDefTestSub, "no id"))
	assert.True(t, cerrors.IsInvalidArgument(err))
}

func TestListRoleDefinitionsByScopeAndFilter(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	const groupRoleID = "c0c0c0c0-0000-0000-0000-000000000009"

	_, err := m.UpsertRoleDefinition(ctx, roleDefConfig(groupRoleID, roleDefTestGroup, "group role"))
	require.NoError(t, err)
	_, err = m.UpsertRoleDefinition(ctx, roleDefConfig(roleDefTestID, roleDefTestSub, "sub role"))
	require.NoError(t, err)
	_, err = m.CreateRole(ctx, driver.RoleConfig{Name: "unreadable", AssumeRolePolicyDoc: "not json"})
	require.NoError(t, err)

	tests := []struct {
		name, scope string
		filter      driver.AzureRoleDefinitionFilter
		want        []string
	}{
		{"at the subscription, not below", roleDefTestSub, driver.AzureRoleDefinitionFilter{Type: "customrole"}, []string{"sub role"}},
		{"at a resource of the group", roleDefTestGroup + "/providers/P/t/n", driver.AzureRoleDefinitionFilter{Type: "CustomRole"},
			[]string{"sub role", "group role"}},
		{"group name is a whole segment", roleDefTestGroup + "0", driver.AzureRoleDefinitionFilter{Type: "CustomRole"}, []string{"sub role"}},
		{"tenant root", "/", driver.AzureRoleDefinitionFilter{Type: "CustomRole"}, []string{"sub role", "group role"}},
		{"built-in by name", roleDefTestSub, driver.AzureRoleDefinitionFilter{RoleName: "READER"}, []string{"Reader"}},
		{"name and type disagree", roleDefTestSub, driver.AzureRoleDefinitionFilter{RoleName: "Reader", Type: "CustomRole"}, nil},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			list, err := m.ListRoleDefinitions(ctx, tc.scope, tc.filter)
			require.NoError(t, err)

			var got []string
			for i := range list {
				got = append(got, list[i].RoleName)
			}

			assert.Equal(t, tc.want, got)
		})
	}

	_, err = m.GetRoleDefinition(ctx, roleDefTestSub, "unreadable")
	assert.Equal(t, cerrors.Internal, cerrors.GetCode(err))

	_, err = m.DeleteRoleDefinition(ctx, "unreadable")
	assert.Equal(t, cerrors.Internal, cerrors.GetCode(err))
}

// TestDeleteRoleDefinitionInUse: a role with assignments stays, whatever the
// case of the GUID in the assignment, and goes once they are gone.
func TestDeleteRoleDefinitionInUse(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	_, err := m.UpsertRoleDefinition(ctx, roleDefConfig(roleDefTestID, roleDefTestSub, "used"))
	require.NoError(t, err)

	cfg := putTestConfig()
	cfg.RoleDefinitionID = roleDefTestSub + "/providers/Microsoft.Authorization/roleDefinitions/" + roleDefTestID

	_, _, err = m.PutRoleAssignment(ctx, &cfg)
	require.NoError(t, err)

	_, err = m.DeleteRoleDefinition(ctx, roleDefTestID)
	requireReason(t, err, cerrors.FailedPrecondition, driver.AzureReasonRoleDefinitionInUse)

	_, err = m.DeleteRoleAssignment(ctx, cfg.ID)
	require.NoError(t, err)

	gone, err := m.DeleteRoleDefinition(ctx, roleDefTestID)
	require.NoError(t, err)
	assert.Equal(t, "used", gone.RoleName)

	_, err = m.DeleteRoleDefinition(ctx, roleDefTestID)
	requireReason(t, err, cerrors.NotFound, driver.AzureReasonRoleDefinitionNotFound)
}

// TestPutRoleAssignmentChecksTheRoleDefinition: an assignment names a role
// definition that exists and that is assignable at its scope.
func TestPutRoleAssignmentChecksTheRoleDefinition(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	group := roleDefConfig(roleDefTestID, roleDefTestGroup, "group only")
	_, err := m.UpsertRoleDefinition(ctx, group)
	require.NoError(t, err)

	const mgRoleID = "c0c0c0c0-0000-0000-0000-00000000000a"

	_, err = m.UpsertRoleDefinition(ctx,
		roleDefConfig(mgRoleID, "/providers/Microsoft.Management/managementGroups/mg1", "anywhere under a group"))
	require.NoError(t, err)

	tests := []struct {
		name, role, scope, reason string
	}{
		{"unknown role", "c0c0c0c0-0000-0000-0000-0000000000ff", roleDefTestSub, driver.AzureReasonRoleDefinitionNotFound},
		{"above the assignable scope", roleDefTestID, roleDefTestSub, driver.AzureReasonRoleNotAssignable},
		{"beside the assignable scope", roleDefTestID, roleDefTestGroup + "0", driver.AzureReasonRoleNotAssignable},
		{"at the assignable scope in another case", roleDefTestID, "/subscriptions/S1/resourcegroups/RG1", ""},
		{"below the assignable scope", roleDefTestID, roleDefTestGroup + "/providers/P/t/n", ""},
		{"management group role at a subscription", mgRoleID, roleDefTestSub, ""},
	}

	for i, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := m.PutRoleAssignment(ctx, &driver.RoleAssignmentConfig{
				ID: fmt.Sprintf("0f0f0f0f-0000-0000-0000-0000000001%02d", i), RoleDefinitionID: tc.role,
				PrincipalID: putTestUser, Scope: tc.scope,
			})
			if tc.reason == "" {
				require.NoError(t, err)
				return
			}

			requireReason(t, err, cerrors.InvalidArgument, tc.reason)
		})
	}
}
