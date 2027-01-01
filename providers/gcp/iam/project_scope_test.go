package iam

import (
	"context"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stretchr/testify/require"
)

func TestProjectScopedRoles(t *testing.T) {
	m := newTestMock()
	bg := context.Background()
	pb := scope.WithProject(bg, "p-b")

	if _, err := m.CreateRole(bg, driver.RoleConfig{Name: "r", AssumeRolePolicyDoc: "a"}); err != nil {
		t.Fatalf("create default: %v", err)
	}

	info, err := m.CreateRole(pb, driver.RoleConfig{Name: "r", AssumeRolePolicyDoc: "b"})
	if err != nil {
		t.Fatalf("create p-b with the same id: %v", err)
	}

	if !strings.Contains(info.ARN, "p-b") {
		t.Fatalf("p-b role ARN = %q, want it under p-b", info.ARN)
	}

	tests := []struct {
		name string
		ctx  context.Context
		want string
	}{
		{"unstamped is the default project", bg, "a"},
		{"other project", pb, "b"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := m.GetRole(tc.ctx, "r")
			if err != nil || got.AssumeRolePolicyDoc != tc.want {
				t.Fatalf("GetRole = %+v, %v; want doc %q", got, err, tc.want)
			}

			list, err := m.ListRoles(tc.ctx)
			if err != nil || len(list) != 1 {
				t.Fatalf("ListRoles = %+v, %v; want one role", list, err)
			}
		})
	}

	if list, _ := m.ListRoles(scope.AllProjects(bg)); len(list) != 2 {
		t.Fatalf("AllProjects ListRoles = %d roles, want 2", len(list))
	}

	if err := m.DeleteRole(pb, "r"); err != nil {
		t.Fatalf("delete p-b: %v", err)
	}

	if _, err := m.GetRole(bg, "r"); err != nil {
		t.Fatalf("default role after p-b delete: %v", err)
	}
}

func TestRestoreKeepsRoleProject(t *testing.T) {
	bg := context.Background()
	pb := scope.WithProject(bg, "p-b")
	src := newTestMock()

	pol, err := src.CreatePolicy(bg, driver.PolicyConfig{Name: "pol", PolicyDocument: `{"Statement":[]}`})
	require.NoError(t, err)

	for name, ctx := range map[string]context.Context{"typed": bg, "wire": pb} {
		_, err = src.CreateRole(ctx, driver.RoleConfig{Name: name})
		require.NoError(t, err)
	}

	require.NoError(t, src.AttachRolePolicy(pb, "wire", pol.ARN))

	seg, err := snapshottest.Take(bg, src, snapshot.Options{})
	require.NoError(t, err)

	dst := newTestMock()
	require.NoError(t, dst.Restore(bg, seg))

	for name, ctx := range map[string]context.Context{"typed": bg, "wire": pb} {
		_, err = dst.GetRole(ctx, name)
		require.NoError(t, err, name)
	}

	_, err = dst.GetRole(bg, "wire")
	require.Error(t, err, "the role of p-b is visible in the default project")

	attached, err := dst.ListAttachedRolePolicies(pb, "wire")
	require.NoError(t, err)
	require.Len(t, attached, 1)
}
