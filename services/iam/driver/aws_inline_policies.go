package driver

import "context"

// RolePolicies is an OPTIONAL capability, discovered by type assertion: the
// inline policies of an AWS role.
type RolePolicies interface {
	PutRolePolicy(ctx context.Context, roleName, policyName, policyDocument string) error
	GetRolePolicy(ctx context.Context, roleName, policyName string) (string, error)
	DeleteRolePolicy(ctx context.Context, roleName, policyName string) error
	ListRolePolicies(ctx context.Context, roleName string) ([]string, error)
}

// UserPolicies is an OPTIONAL capability, discovered by type assertion: the
// inline policies of an AWS user.
type UserPolicies interface {
	PutUserPolicy(ctx context.Context, userName, policyName, policyDocument string) error
	GetUserPolicy(ctx context.Context, userName, policyName string) (string, error)
	DeleteUserPolicy(ctx context.Context, userName, policyName string) error
	ListUserPolicies(ctx context.Context, userName string) ([]string, error)
}

// GroupPolicies is an OPTIONAL capability, discovered by type assertion: the
// attached and inline policies of an AWS group.
type GroupPolicies interface {
	AttachGroupPolicy(ctx context.Context, groupName, policyARN string) error
	DetachGroupPolicy(ctx context.Context, groupName, policyARN string) error
	ListAttachedGroupPolicies(ctx context.Context, groupName string) ([]string, error)
	PutGroupPolicy(ctx context.Context, groupName, policyName, policyDocument string) error
	GetGroupPolicy(ctx context.Context, groupName, policyName string) (string, error)
	DeleteGroupPolicy(ctx context.Context, groupName, policyName string) error
	ListGroupPolicies(ctx context.Context, groupName string) ([]string, error)
}
