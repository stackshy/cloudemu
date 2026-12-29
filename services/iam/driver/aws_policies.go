package driver

import "context"

// PolicyChecks is the optional AWS capability that checks policy documents and
// filters. CreateRole and CreatePolicy take any document from a Go caller.
type PolicyChecks interface {
	// CheckPolicyDocument checks the document of a policy of that kind. An
	// empty document is left to the operation that takes it.
	CheckPolicyDocument(ctx context.Context, kind PolicyDocumentKind, doc string) error
	// CheckAuthorizationDetailsFilter checks the entity kinds a
	// GetAccountAuthorizationDetails request asks for.
	CheckAuthorizationDetailsFilter(ctx context.Context, kinds []string) error
}

// PolicyDocumentKind tells where a policy document is used. IAM words the
// refusal of a bad document differently for each.
type PolicyDocumentKind int

// Policy document kinds.
const (
	ManagedPolicyDocument PolicyDocumentKind = iota
	InlinePolicyDocument
	TrustPolicyDocument
)

// PolicyEntityLister is an OPTIONAL capability, discovered by type assertion:
// it lists the AWS users, groups and roles that have a managed policy.
type PolicyEntityLister interface {
	ListEntitiesForPolicy(ctx context.Context, policyARN string) (PolicyEntities, error)
}

// PolicyAttachmentCounter is an OPTIONAL capability, discovered by type
// assertion: it counts the users, groups and roles an AWS managed policy is
// attached to.
type PolicyAttachmentCounter interface {
	PolicyAttachmentCount(ctx context.Context, policyARN string) (int, error)
}

// PermissionsBoundaries is an OPTIONAL capability, discovered by type
// assertion: the permissions boundaries of AWS roles and users.
type PermissionsBoundaries interface {
	PutRolePermissionsBoundary(ctx context.Context, roleName, boundaryARN string) error
	DeleteRolePermissionsBoundary(ctx context.Context, roleName string) error
	RolePermissionsBoundary(ctx context.Context, roleName string) (string, error)
	PutUserPermissionsBoundary(ctx context.Context, userName, boundaryARN string) error
	DeleteUserPermissionsBoundary(ctx context.Context, userName string) error
	UserPermissionsBoundary(ctx context.Context, userName string) (string, error)
}

// PolicySimulator is an OPTIONAL capability, discovered by type assertion: it
// evaluates AWS policies without making a call.
type PolicySimulator interface {
	SimulatePrincipalPolicy(
		ctx context.Context, policySourceARN string, actions, resourceARNs, extraPolicies []string, condCtx map[string]string,
	) ([]SimulationResult, error)
	SimulateCustomPolicy(
		ctx context.Context, policyDocs, actions, resourceARNs []string, condCtx map[string]string,
	) ([]SimulationResult, error)
}
