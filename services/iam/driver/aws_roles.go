package driver

import "context"

// RoleTagger is an OPTIONAL capability, discovered by type assertion: the tags
// of an AWS role.
type RoleTagger interface {
	TagRole(ctx context.Context, roleName string, tags map[string]string) error
	UntagRole(ctx context.Context, roleName string, keys []string) error
	ListRoleTags(ctx context.Context, roleName string) (map[string]string, error)
}

// RoleUpdater is an OPTIONAL capability, discovered by type assertion: it
// changes an AWS role in place. A nil field stays as it is.
type RoleUpdater interface {
	UpdateRole(ctx context.Context, roleName string, description *string, maxSessionDuration *int) error
	UpdateAssumeRolePolicy(ctx context.Context, roleName, policyDocument string) error
}

// ServiceLinkedRoleCreator is an OPTIONAL capability, discovered by type
// assertion: it creates the role an AWS service uses.
type ServiceLinkedRoleCreator interface {
	CreateServiceLinkedRole(
		ctx context.Context, awsServiceName, customSuffix, description string,
	) (*RoleInfo, error)
}
