package iam

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// TestDeleteRoleAssignmentsUnder removes the assignments scoped at a resource
// and under it, and leaves a prefix sibling's and the group's alone.
func TestDeleteRoleAssignmentsUnder(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	const (
		group = "/subscriptions/s/resourceGroups/rg1"
		res   = group + "/providers/P/t/a"
		role  = "acdd72a7-3385-48ef-bd42-f606fba81ae7"
	)

	scopes := map[string]string{
		"11111111-0000-0000-0000-000000000001": res,
		"11111111-0000-0000-0000-000000000002": res + "/c/x",
		"11111111-0000-0000-0000-000000000003": group + "/providers/P/t/ab",
		"11111111-0000-0000-0000-000000000004": group,
	}

	for id, scope := range scopes {
		_, _, err := m.PutRoleAssignment(ctx, &driver.RoleAssignmentConfig{
			ID: id, RoleDefinitionID: role, PrincipalID: id, Scope: scope,
		})
		require.NoError(t, err)
	}

	m.DeleteRoleAssignmentsUnder("/SUBSCRIPTIONS/s/resourcegroups/RG1/providers/p/T/A")

	for id, scope := range scopes {
		_, err := m.GetRoleAssignment(ctx, id)
		gone := err != nil

		wantGone := scope == res || scope == res+"/c/x"
		if gone != wantGone {
			t.Errorf("assignment at %s: gone=%v, want %v", scope, gone, wantGone)
		}
	}
}
