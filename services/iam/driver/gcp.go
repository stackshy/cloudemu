package driver

import "context"

// GCPExtras is an optional capability for GCP-only IAM operations.
// It covers in-place update, disable, undelete, the soft-deleted state and the
// rules of the IAM v1 requests, which the portable interface has no place for.
// providers/gcp/iam implements it and the GCP wire handler type-asserts for it.
type GCPExtras interface {
	UpdateUser(ctx context.Context, name string, tags map[string]string) (*UserInfo, error)
	UndeleteUser(ctx context.Context, nameOrUniqueID string) (*UserInfo, error)
	SetUserDisabled(ctx context.Context, name string, disabled bool) error
	UserDisabled(name string) bool
	UserByUniqueID(id string) (string, bool)

	SetAccessKeyDisabled(ctx context.Context, userName, accessKeyID string, disabled bool) error
	AccessKeyDisabled(accessKeyID string) bool

	UpdateRole(ctx context.Context, name, doc string) (*RoleInfo, error)
	DeletedRole(ctx context.Context, name string) (*RoleInfo, bool)
	DeletedRoles(ctx context.Context) []RoleInfo
	UndeleteRole(ctx context.Context, name string) (*RoleInfo, error)

	// CheckParent refuses a parent that is not "projects/{project ID or number}"
	// or "organizations/{organization ID}".
	CheckParent(parent string) error
	// CheckRolePermissions refuses a permission that a custom role of parent
	// cannot include.
	CheckRolePermissions(parent string, permissions []string) error
}
