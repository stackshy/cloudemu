package iam

import (
	"context"
	"sort"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// RoleAssignmentConfig is the input to PutRoleAssignment: an Azure RBAC
// (principal, roleDefinition, scope) binding. It has no AWS-shaped equivalent,
// so it lives on the concrete Mock rather than the driver.IAM interface: the
// Azure wire server (server/azure/iam) calls these methods directly.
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

const (
	// defaultPrincipalType is what Azure records when principalType is omitted.
	defaultPrincipalType = "User"

	// conditionVersionV2 is the only condition language version Azure accepts,
	// and the one it applies when a condition is given without a version.
	conditionVersionV2 = "2.0"
)

// PutRoleAssignment creates the role assignment, or updates it when the id is
// already taken, and reports whether it was created. It enforces atomically
// the rules real Azure applies:
//   - the id must be a GUID (InvalidArgument);
//   - an existing assignment keeps its principal, role definition and scope;
//     only description, condition, conditionVersion, principalType and the
//     delegated identity may change (FailedPrecondition otherwise);
//   - a (principal, role definition, scope) triple is bound at most once
//     (AlreadyExists for a second id).
func (m *Mock) PutRoleAssignment(_ context.Context, cfg *RoleAssignmentConfig) (*RoleAssignmentInfo, bool, error) {
	if err := validateRoleAssignmentConfig(cfg); err != nil {
		return nil, false, err
	}

	// Work on a copy so the defaults below do not leak into the caller's value.
	own := *cfg
	cfg = &own

	if cfg.PrincipalType == "" {
		cfg.PrincipalType = defaultPrincipalType
	}

	if cfg.Condition != "" && cfg.ConditionVersion == "" {
		cfg.ConditionVersion = conditionVersionV2
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.opts.Clock.Now().UTC().Format(timeFormat)

	if existing, ok := m.roleAssignments[cfg.ID]; ok {
		if !sameBinding(existing, cfg) {
			return nil, false, cerrors.New(cerrors.FailedPrecondition,
				"Tenant ID, application ID, principal ID, and scope are not allowed to be updated.")
		}

		existing.PrincipalType = cfg.PrincipalType
		existing.Description = cfg.Description
		existing.Condition = cfg.Condition
		existing.ConditionVersion = cfg.ConditionVersion
		existing.DelegatedManagedIdentityResourceID = cfg.DelegatedManagedIdentityResourceID
		existing.UpdatedOn = now

		out := *existing

		return &out, false, nil
	}

	for _, a := range m.roleAssignments {
		if sameBinding(a, cfg) {
			return nil, false, cerrors.New(cerrors.AlreadyExists, "The role assignment already exists.")
		}
	}

	info := &RoleAssignmentInfo{
		ID:                                 cfg.ID,
		RoleDefinitionID:                   cfg.RoleDefinitionID,
		PrincipalID:                        cfg.PrincipalID,
		PrincipalType:                      cfg.PrincipalType,
		Scope:                              cfg.Scope,
		Description:                        cfg.Description,
		Condition:                          cfg.Condition,
		ConditionVersion:                   cfg.ConditionVersion,
		DelegatedManagedIdentityResourceID: cfg.DelegatedManagedIdentityResourceID,
		CreatedOn:                          now,
		UpdatedOn:                          now,
	}

	m.roleAssignments[cfg.ID] = info

	out := *info

	return &out, true, nil
}

func validateRoleAssignmentConfig(cfg *RoleAssignmentConfig) error {
	switch {
	case !IsGUID(cfg.ID):
		return cerrors.Newf(cerrors.InvalidArgument,
			"The role assignment ID '%s' is not valid. The role assignment ID must be a GUID.", cfg.ID)
	case cfg.RoleDefinitionID == "":
		return cerrors.New(cerrors.InvalidArgument, "roleDefinitionId is required")
	case cfg.PrincipalID == "":
		return cerrors.New(cerrors.InvalidArgument, "principalId is required")
	}

	return nil
}

// sameBinding reports whether a stored assignment binds the same principal to
// the same role definition at the same scope as cfg. Scopes and ids compare
// case-insensitively, as ARM resource ids do.
func sameBinding(a *RoleAssignmentInfo, cfg *RoleAssignmentConfig) bool {
	return strings.EqualFold(a.PrincipalID, cfg.PrincipalID) &&
		strings.EqualFold(a.Scope, cfg.Scope) &&
		strings.EqualFold(roleAssignmentGUID(a.RoleDefinitionID), roleAssignmentGUID(cfg.RoleDefinitionID))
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

// GetRoleAssignment returns the role assignment with the given id.
func (m *Mock) GetRoleAssignment(_ context.Context, id string) (*RoleAssignmentInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	a, ok := m.roleAssignments[id]
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "role assignment %q not found", id)
	}

	out := *a

	return &out, nil
}

// DeleteRoleAssignment removes a role assignment and returns the deleted
// state, so the caller can echo it back per Azure's DELETE semantics.
func (m *Mock) DeleteRoleAssignment(_ context.Context, id string) (*RoleAssignmentInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	a, ok := m.roleAssignments[id]
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "role assignment %q not found", id)
	}

	delete(m.roleAssignments, id)

	out := *a

	return &out, nil
}

// PurgeResourceGroup deletes every role assignment scoped to the resource
// group or to a resource inside it, so a resource-group delete takes its role
// assignments with it. Assignments at the subscription or a management group
// stay, as do role definitions, which are not resource-group resources.
func (m *Mock) PurgeResourceGroup(_ context.Context, subscription, resourceGroup string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for id, a := range m.roleAssignments {
		if scope.IDInResourceGroup(a.Scope, subscription, resourceGroup) {
			delete(m.roleAssignments, id)
		}
	}

	return nil
}

// ListRoleAssignments returns every stored role assignment, ordered by id for
// deterministic listing. Scope narrowing and $filter evaluation are ARM/REST
// query concerns handled by the wire layer (server/azure/iam).
func (m *Mock) ListRoleAssignments(_ context.Context) ([]RoleAssignmentInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]RoleAssignmentInfo, 0, len(m.roleAssignments))
	for _, a := range m.roleAssignments {
		out = append(out, *a)
	}

	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })

	return out, nil
}

// RoleAssignmentsForRoleDefinition returns every stored role assignment whose
// roleDefinitionId resolves (by trailing GUID) to roleDefinitionGUID. The
// wire layer's RoleDefinition delete guard uses this reverse lookup to reject
// deleting a role definition that active assignments still reference,
// matching real Azure's RoleDefinitionHasAssignments error.
func (m *Mock) RoleAssignmentsForRoleDefinition(_ context.Context, roleDefinitionGUID string) ([]RoleAssignmentInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var out []RoleAssignmentInfo

	for _, a := range m.roleAssignments {
		if roleAssignmentGUID(a.RoleDefinitionID) == roleDefinitionGUID {
			out = append(out, *a)
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })

	return out, nil
}

// roleAssignmentGUID returns the trailing GUID segment of a roleDefinitionId,
// i.e. everything after the final "/". A bare id with no slash is returned
// unchanged. This mirrors server/azure/iam's roleDefinitionGUID helper so a
// relative reference and a fully scope-qualified one to the same role compare
// equal; the two packages don't share the helper to avoid a needless coupling
// over a two-line string operation.
func roleAssignmentGUID(roleDefinitionID string) string {
	trimmed := strings.TrimRight(roleDefinitionID, "/")
	if idx := strings.LastIndex(trimmed, "/"); idx >= 0 {
		return trimmed[idx+1:]
	}

	return trimmed
}
