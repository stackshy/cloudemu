package iam

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

func TestRoleViewFull(t *testing.T) {
	m, _ := newLifecycleMock()

	for view, want := range map[string]bool{"": false, "BASIC": false, "FULL": true} {
		if got, err := m.RoleViewFull(context.Background(), view); err != nil || got != want {
			t.Errorf("RoleViewFull(%q) = %v, %v; want %v", view, got, err, want)
		}
	}

	_, err := m.RoleViewFull(context.Background(), "full")
	requireInvalid(t, err, `Invalid value at 'view' (type.googleapis.com/google.iam.admin.v1.RoleView), "full"`)
}

func TestListPageSize(t *testing.T) {
	m, _ := newLifecycleMock()

	for list, limits := range map[driver.GCPList]struct{ def, limit int }{
		driver.GCPListServiceAccounts:      {20, 100},
		driver.GCPListRoles:                {300, 1000},
		driver.GCPQueryGrantableRoles:      {300, 2000},
		driver.GCPQueryTestablePermissions: {100, 1000},
	} {
		for requested, want := range map[int]int{0: limits.def, 1: 1, limits.limit: limits.limit, limits.limit + 1: limits.limit} {
			if got, err := m.ListPageSize(context.Background(), list, requested); err != nil || got != want {
				t.Errorf("ListPageSize(%s, %d) = %d, %v; want %d", list, requested, got, err, want)
			}
		}

		_, err := m.ListPageSize(context.Background(), list, -1)
		requireInvalid(t, err, "Invalid value for page_size: -1. It must not be negative.")
	}
}

func TestCheckPageToken(t *testing.T) {
	m, _ := newLifecycleMock()

	if err := m.CheckPageToken(context.Background(), "dG9r", "roles", "roles"); err != nil {
		t.Errorf("token of the same list: %v, want nil", err)
	}

	requireInvalid(t, m.CheckPageToken(context.Background(), "dG9r", "roles", "accounts"), `Invalid value for page_token: "dG9r". `+
		"Except for page_size, all arguments must match the call that returned the token.")
}
