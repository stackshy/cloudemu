package iam

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// Values of the RoleView enum.
// https://cloud.google.com/iam/docs/reference/rest/v1/RoleView
const (
	viewBasic = "BASIC"
	viewFull  = "FULL"
)

// The default and the largest page size of each list method.
const (
	defaultAccountsPage  = 20
	maxAccountsPage      = 100
	defaultRolesPage     = 300
	maxRolesPage         = 1000
	defaultGrantablePage = 300
	maxGrantablePage     = 2000
	defaultTestablePage  = 100
	maxTestablePage      = 1000
)

// RoleViewFull reports whether view is FULL. An empty view is BASIC.
func (*Mock) RoleViewFull(_ context.Context, view string) (bool, error) {
	switch view {
	case "", viewBasic:
		return false, nil
	case viewFull:
		return true, nil
	}

	return false, cerrors.Newf(cerrors.InvalidArgument,
		"Invalid value at 'view' (type.googleapis.com/google.iam.admin.v1.RoleView), %q", view)
}

// ListPageSize applies the default of list to a zero size and its limit to a
// larger one. A negative size is refused.
func (*Mock) ListPageSize(_ context.Context, list driver.GCPList, requested int) (int, error) {
	if requested < 0 {
		return 0, cerrors.Newf(cerrors.InvalidArgument, "Invalid value for page_size: %d. It must not be negative.", requested)
	}

	def, limit := pageLimits(list)
	if requested == 0 {
		return def, nil
	}

	return min(requested, limit), nil
}

func pageLimits(list driver.GCPList) (def, limit int) {
	switch list {
	case driver.GCPListServiceAccounts:
		return defaultAccountsPage, maxAccountsPage
	case driver.GCPQueryGrantableRoles:
		return defaultGrantablePage, maxGrantablePage
	case driver.GCPQueryTestablePermissions:
		return defaultTestablePage, maxTestablePage
	case driver.GCPListRoles:
	}

	return defaultRolesPage, maxRolesPage
}

// CheckPageToken refuses a token returned for another list or for other
// arguments. https://google.aip.dev/158
func (*Mock) CheckPageToken(_ context.Context, token, issuedFor, current string) error {
	if issuedFor == current {
		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument, "Invalid value for page_token: %q. "+
		"Except for page_size, all arguments must match the call that returned the token.", token)
}
