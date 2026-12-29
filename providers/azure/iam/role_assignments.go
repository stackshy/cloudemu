package iam

import (
	"context"
	"sort"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

var (
	_ driver.AzureRoleAssignments = (*Mock)(nil)
	_ scope.TreeMover             = (*Mock)(nil)
)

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
//     (AlreadyExists for a second id);
//   - the role definition exists and one of its assignable scopes covers the
//     assignment's scope (InvalidArgument).
func (m *Mock) PutRoleAssignment(_ context.Context, cfg *driver.RoleAssignmentConfig) (*driver.RoleAssignmentInfo, bool, error) {
	if err := m.CheckRoleAssignment(cfg); err != nil {
		return nil, false, err
	}

	return m.putRoleAssignment(cfg, true)
}

// CheckRoleAssignment implements driver.AzureRoleAssignments.
//
//cloudemu:nointercept checks a request before the intercepted call; no Azure operation
func (*Mock) CheckRoleAssignment(cfg *driver.RoleAssignmentConfig) error {
	if !driver.IsGUID(cfg.ID) {
		return cerrors.NewReasonf(cerrors.InvalidArgument, "InvalidRoleAssignmentId",
			"The role assignment ID '%s' is not valid. The role assignment ID must be a GUID.", cfg.ID)
	}

	_, err := normalizeRoleAssignmentConfig(cfg)

	return err
}

// CreateRoleAssignment stores a new role assignment and fails with
// AlreadyExists when the id is taken or the (principal, role definition,
// scope) triple is already bound. Unlike PutRoleAssignment it never updates
// and accepts any non-empty id, as it always has for library callers.
//
// Deprecated: use PutRoleAssignment, which follows Azure's create-or-update
// semantics and GUID naming rule.
//
//nolint:gocritic // the signature stays as library callers know it.
func (m *Mock) CreateRoleAssignment(_ context.Context, cfg driver.RoleAssignmentConfig) (*driver.RoleAssignmentInfo, error) {
	if cfg.ID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "role assignment id is required")
	}

	info, _, err := m.putRoleAssignment(&cfg, false)

	return info, err
}

// putRoleAssignment is PutRoleAssignment without the GUID name check. With
// allowUpdate false an existing id is AlreadyExists instead of an update.
func (m *Mock) putRoleAssignment(in *driver.RoleAssignmentConfig, allowUpdate bool) (*driver.RoleAssignmentInfo, bool, error) {
	cfg, err := normalizeRoleAssignmentConfig(in)
	if err != nil {
		return nil, false, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.checkAssignable(cfg.RoleDefinitionID, cfg.Scope); err != nil {
		return nil, false, err
	}

	now := m.opts.Clock.Now().UTC().Format(timeFormat)

	if existing, ok := m.roleAssignments[cfg.ID]; ok {
		if !allowUpdate {
			return nil, false, cerrors.Newf(cerrors.AlreadyExists, "a role assignment with id %q already exists", cfg.ID)
		}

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

	info := &driver.RoleAssignmentInfo{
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

// normalizeRoleAssignmentConfig checks the required fields and returns a copy
// of in with the canonical scope and Azure's defaults applied, so the caller's
// value is never modified.
func normalizeRoleAssignmentConfig(in *driver.RoleAssignmentConfig) (*driver.RoleAssignmentConfig, error) {
	if in.RoleDefinitionID == "" {
		return nil, missingProperty("properties.roleDefinitionId")
	}

	if in.PrincipalID == "" {
		return nil, missingProperty("properties.principalId")
	}

	cfg := *in
	cfg.Scope = driver.CanonicalScope(cfg.Scope)

	if cfg.PrincipalType == "" {
		cfg.PrincipalType = defaultPrincipalType
	}

	if cfg.Condition != "" && cfg.ConditionVersion == "" {
		cfg.ConditionVersion = conditionVersionV2
	}

	return &cfg, nil
}

func missingProperty(name string) error {
	return cerrors.NewReason(cerrors.InvalidArgument, "MissingProperty", name+" is required")
}

// sameBinding reports whether a stored assignment binds the same principal to
// the same role definition at the same scope as cfg. Scopes and ids compare
// case-insensitively, as ARM resource ids do.
func sameBinding(a *driver.RoleAssignmentInfo, cfg *driver.RoleAssignmentConfig) bool {
	return strings.EqualFold(a.PrincipalID, cfg.PrincipalID) &&
		strings.EqualFold(a.Scope, cfg.Scope) &&
		strings.EqualFold(roleAssignmentGUID(a.RoleDefinitionID), roleAssignmentGUID(cfg.RoleDefinitionID))
}

// GetRoleAssignment returns the role assignment with the given id.
func (m *Mock) GetRoleAssignment(_ context.Context, id string) (*driver.RoleAssignmentInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	a, ok := m.roleAssignments[id]
	if !ok {
		return nil, roleAssignmentNotFound(id)
	}

	out := *a

	return &out, nil
}

// CheckRoleAssignmentScope refuses the role assignment a for a request at
// another scope than its own: the same id is not found there.
//
//cloudemu:nointercept GetRoleAssignment is the operation
func (*Mock) CheckRoleAssignmentScope(a *driver.RoleAssignmentInfo, at string) error {
	if strings.EqualFold(driver.CanonicalScope(a.Scope), driver.CanonicalScope(at)) {
		return nil
	}

	return roleAssignmentNotFound(a.ID)
}

func roleAssignmentNotFound(id string) error {
	return cerrors.NewReason(cerrors.NotFound, "RoleAssignmentNotFound", "The role assignment '"+id+"' is not found.")
}

// DeleteRoleAssignment removes a role assignment and returns the deleted
// state, so the caller can echo it back per Azure's DELETE semantics.
func (m *Mock) DeleteRoleAssignment(ctx context.Context, id string) (_ *driver.RoleAssignmentInfo, err error) {
	defer m.Extensions().DeletedID(ctx, &err, id)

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

// Purge deletes every role assignment scoped to the resource
// group or to a resource inside it, so a resource-group delete takes its role
// assignments with it. Assignments at the subscription or a management group
// stay, as do role definitions, which are not resource-group resources.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for id, a := range m.roleAssignments {
		if scope.IDInResourceGroup(a.Scope, in.Subscription, in.ResourceGroup) {
			delete(m.roleAssignments, id)
		}
	}

	return nil
}

// MoveTree drops the role assignments on a resource that moved. Azure does not
// move them with it.
//
//cloudemu:nointercept part of a resource move, not a role assignment operation
func (m *Mock) MoveTree(_ context.Context, mv scope.Move) error {
	m.DeleteRoleAssignmentsUnder(mv.ResourceID)

	return nil
}

// DeleteRoleAssignmentsUnder removes every role assignment scoped at id or
// under it. A resource that moves to another resource group leaves its role
// assignments behind as orphans, which Azure deletes; this does the same so a
// new resource at the old id does not inherit them.
func (m *Mock) DeleteRoleAssignmentsUnder(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	for k, a := range m.roleAssignments {
		if _, ok := scope.MovedID(a.Scope, id, id); ok {
			delete(m.roleAssignments, k)
		}
	}
}

// ListRoleAssignments returns every stored role assignment, ordered by id for
// deterministic listing. Scope narrowing and $filter evaluation are ARM/REST
// query concerns handled by the wire layer (server/azure/iam).
func (m *Mock) ListRoleAssignments(_ context.Context) ([]driver.RoleAssignmentInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]driver.RoleAssignmentInfo, 0, len(m.roleAssignments))
	for _, a := range m.roleAssignments {
		out = append(out, *a)
	}

	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })

	return out, nil
}

// RoleAssignmentsForRoleDefinition returns every stored role assignment whose
// roleDefinitionId resolves (by trailing GUID) to roleDefinitionGUID.
func (m *Mock) RoleAssignmentsForRoleDefinition(_ context.Context, roleDefinitionGUID string) ([]driver.RoleAssignmentInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.assignmentsOfRoleLocked(roleDefinitionGUID), nil
}

// assignmentsOfRoleLocked returns the assignments that name the role
// definition, ordered by id. GUIDs compare case-insensitively, as ARM ids do.
func (m *Mock) assignmentsOfRoleLocked(roleDefinitionGUID string) []driver.RoleAssignmentInfo {
	var out []driver.RoleAssignmentInfo

	for _, a := range m.roleAssignments {
		if strings.EqualFold(roleAssignmentGUID(a.RoleDefinitionID), roleDefinitionGUID) {
			out = append(out, *a)
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })

	return out
}

// roleAssignmentGUID returns the trailing GUID segment of a roleDefinitionId,
// i.e. everything after the final "/", so a relative reference and a fully
// scope-qualified one to the same role compare equal. A bare id with no slash
// is returned unchanged.
func roleAssignmentGUID(roleDefinitionID string) string {
	trimmed := strings.TrimRight(roleDefinitionID, "/")
	if idx := strings.LastIndex(trimmed, "/"); idx >= 0 {
		return trimmed[idx+1:]
	}

	return trimmed
}
