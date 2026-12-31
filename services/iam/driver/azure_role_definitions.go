package driver

import "context"

// AzureRolePermission is one permissions entry of a role definition.
type AzureRolePermission struct {
	Actions        []string
	NotActions     []string
	DataActions    []string
	NotDataActions []string
}

// AzureRoleDefinitionConfig is the input to UpsertRoleDefinition. The times
// are not part of it: ARM treats them as read-only.
type AzureRoleDefinitionConfig struct {
	ID               string // the {id} segment of the ARM id, a GUID
	Scope            string // where the definition is written
	RoleName         string
	Description      string
	Type             string // empty means "CustomRole"
	Permissions      []AzureRolePermission
	AssignableScopes []string // empty means Scope
}

// AzureRoleDefinition is a stored custom role or a built-in one.
type AzureRoleDefinition struct {
	ID               string
	Scope            string // where it was written; for a built-in, "/" or the subscription prefix of the scope it was read at
	RoleName         string
	Description      string
	Type             string // "CustomRole" or "BuiltInRole"
	Permissions      []AzureRolePermission
	AssignableScopes []string
	CreatedOn        string
	UpdatedOn        string
}

// AzureRoleDefinitionFilter narrows ListRoleDefinitions. An empty field
// matches everything; both compare case-insensitively.
type AzureRoleDefinitionFilter struct {
	RoleName string
	Type     string
}

// Reasons of the errors AzureRoleDefinitions returns.
const (
	// AzureReasonRoleDefinitionNotFound: no role definition has the id.
	AzureReasonRoleDefinitionNotFound = "RoleDefinitionDoesNotExist"
	// AzureReasonRoleDefinitionBuiltIn: a built-in role is read-only.
	AzureReasonRoleDefinitionBuiltIn = "RoleDefinitionUpdateConflict"
	// AzureReasonRoleNameTaken: another role of the tenant has the name.
	AzureReasonRoleNameTaken = "RoleDefinitionWithSameNameExists"
	// AzureReasonRoleDefinitionInUse: role assignments still use the role.
	AzureReasonRoleDefinitionInUse = "RoleDefinitionHasAssignments"
	// AzureReasonAssignableScopeInvalid: an assignable scope is not allowed.
	AzureReasonAssignableScopeInvalid = "LinkedAuthorizationFailed"
	// AzureReasonRoleNotAssignable: no assignable scope covers the assignment.
	AzureReasonRoleNotAssignable = "RoleAssignmentScopeNotAssignableToRoleDefinition"
)

// AzureRoleDefinitions is an optional capability: Azure RBAC role definitions.
// It covers the built-in roles too. Every write is one atomic step, so a
// reader never sees a definition missing while it is updated.
// providers/azure/iam implements it.
type AzureRoleDefinitions interface {
	// UpsertRoleDefinition creates a custom role or replaces the one it names.
	// A replaced role keeps its createdOn.
	UpsertRoleDefinition(ctx context.Context, cfg *AzureRoleDefinitionConfig) (*AzureRoleDefinition, error)
	// GetRoleDefinition returns the custom or built-in role with the id.
	// A built-in role exists at every scope. Its Scope is "/subscriptions/{id}"
	// when read at or below a subscription, including a resource group, and "/" otherwise.
	GetRoleDefinition(ctx context.Context, scope, id string) (*AzureRoleDefinition, error)
	// ListRoleDefinitions returns the roles available at a scope.
	// These are the built-in roles, then the custom roles written at scope or
	// above it, each group ordered by id.
	ListRoleDefinitions(ctx context.Context, scope string, filter AzureRoleDefinitionFilter) ([]AzureRoleDefinition, error)
	// DeleteRoleDefinition removes a custom role that has no role assignments.
	// It returns what it removed.
	// It refuses a built-in role and a role that role assignments still use.
	DeleteRoleDefinition(ctx context.Context, id string) (*AzureRoleDefinition, error)
}
