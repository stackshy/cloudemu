package driver

import (
	"context"
	"strings"
)

// AzureRoleAssignments is an optional capability: Azure RBAC role assignments,
// which bind a principal to a role definition at a scope.
// providers/azure/iam implements it.
type AzureRoleAssignments interface {
	// PutRoleAssignment creates an assignment or updates the one with the id.
	// The id is a GUID, the principal, role and scope of an assignment never
	// change, and a principal holds a role at a scope only once.
	PutRoleAssignment(ctx context.Context, cfg *RoleAssignmentConfig) (*RoleAssignmentInfo, bool, error)
	// CheckRoleAssignment refuses an id that is no GUID and a missing role or
	// principal, as PutRoleAssignment does.
	CheckRoleAssignment(cfg *RoleAssignmentConfig) error
	// GetRoleAssignment returns the assignment with the id, or NotFound.
	GetRoleAssignment(ctx context.Context, id string) (*RoleAssignmentInfo, error)
	// CheckRoleAssignmentScope refuses a for a request at another scope than
	// its own.
	CheckRoleAssignmentScope(a *RoleAssignmentInfo, at string) error
	// DeleteRoleAssignment removes an assignment and returns it, or NotFound.
	DeleteRoleAssignment(ctx context.Context, id string) (*RoleAssignmentInfo, error)
	// ListRoleAssignments returns every assignment, ordered by id.
	ListRoleAssignments(ctx context.Context) ([]RoleAssignmentInfo, error)
}

// DenyAssignmentInfo is an Azure deny assignment.
type DenyAssignmentInfo struct {
	ID string
}

// AzureDenyAssignments is an optional capability: the deny assignments Azure
// itself creates. No API writes them.
type AzureDenyAssignments interface {
	GetDenyAssignment(ctx context.Context, id string) (*DenyAssignmentInfo, error)
	ListDenyAssignments(ctx context.Context) ([]DenyAssignmentInfo, error)
}

// RoleAssignmentConfig is the input to PutRoleAssignment: an Azure RBAC
// (principal, roleDefinition, scope) binding.
type RoleAssignmentConfig struct {
	ID                                 string // the assignment GUID (the ARM {id} path segment)
	RoleDefinitionID                   string // relative or fully scope-qualified roleDefinitions id
	PrincipalID                        string
	PrincipalType                      string
	Scope                              string
	Description                        string
	Condition                          string
	ConditionVersion                   string
	DelegatedManagedIdentityResourceID string
}

// RoleAssignmentInfo is the stored state of an Azure role assignment,
// returned by every RoleAssignment* method.
type RoleAssignmentInfo struct {
	ID                                 string
	RoleDefinitionID                   string
	PrincipalID                        string
	PrincipalType                      string
	Scope                              string
	Description                        string
	Condition                          string
	ConditionVersion                   string
	DelegatedManagedIdentityResourceID string
	CreatedOn                          string
	UpdatedOn                          string
}

// CanonicalScope returns scope with exactly one leading slash and no trailing
// slash ("/" for the tenant root), so "//subscriptions/x/" and
// "/subscriptions/x" name the same scope.
func CanonicalScope(s string) string {
	return "/" + strings.Trim(s, "/")
}

// IsGUID reports whether s is a GUID in the 8-4-4-4-12 hex form Azure uses
// for role assignment and role definition names.
func IsGUID(s string) bool {
	const guidLen = 36

	if len(s) != guidLen {
		return false
	}

	for i := range len(s) {
		c := s[i]

		switch i {
		case 8, 13, 18, 23: //nolint:mnd // dash positions of the 8-4-4-4-12 form
			if c != '-' {
				return false
			}
		default:
			if !isHexDigit(c) {
				return false
			}
		}
	}

	return true
}

func isHexDigit(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}
