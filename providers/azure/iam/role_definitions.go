package iam

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/providers/azure/iam/builtinroles"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	customRoleType = "CustomRole"

	// managementGroupScopePrefix starts every management group id (lower case).
	managementGroupScopePrefix = "/providers/microsoft.management/managementgroups/"
)

var _ driver.AzureRoleDefinitions = (*Mock)(nil)

// roleDefinitionDoc is a role definition as the roles store keeps it: the
// ARM properties in the role's document, so a role created through the
// portable CreateRole and one created through ARM are the same record.
type roleDefinitionDoc struct {
	RoleName         string              `json:"roleName"`
	Description      string              `json:"description,omitempty"`
	Type             string              `json:"type,omitempty"`
	Permissions      []rolePermissionDoc `json:"permissions,omitempty"`
	AssignableScopes []string            `json:"assignableScopes,omitempty"`
}

type rolePermissionDoc struct {
	Actions        []string `json:"actions,omitempty"`
	NotActions     []string `json:"notActions,omitempty"`
	DataActions    []string `json:"dataActions,omitempty"`
	NotDataActions []string `json:"notDataActions,omitempty"`
}

// UpsertRoleDefinition creates the custom role, or replaces it when the id is
// already taken. It checks the rules real Azure applies and writes under one
// lock:
//   - a built-in role cannot be written (FailedPrecondition);
//   - each assignable scope is a management group, subscription, resource
//     group or resource id (PermissionDenied);
//   - role names are unique in the tenant, whatever scope the roles are
//     written at (AlreadyExists).
//
// An update keeps createdOn and moves updatedOn.
func (m *Mock) UpsertRoleDefinition(
	_ context.Context, cfg *driver.AzureRoleDefinitionConfig,
) (*driver.AzureRoleDefinition, error) {
	if cfg.ID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "role definition id is required")
	}

	if _, ok := builtInRole(cfg.ID); ok {
		return nil, builtInReadOnly(cfg.ID, "modified")
	}

	doc := newRoleDefinitionDoc(cfg)
	path := driver.CanonicalScope(cfg.Scope)

	if err := checkAssignableScopes(path, doc.AssignableScopes); err != nil {
		return nil, err
	}

	raw, err := json.Marshal(doc)
	if err != nil {
		return nil, cerrors.Newf(cerrors.Internal, "could not encode role definition properties: %v", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.checkRoleNameLocked(cfg.ID, doc.RoleName); err != nil {
		return nil, err
	}

	now := m.opts.Clock.Now().UTC().Format(time.RFC3339Nano)

	next := roleData{
		Name:      cfg.ID,
		ID:        idgen.GenerateID("azure-role-"),
		ARN:       m.roleARN(cfg.ID),
		Tags:      map[string]string{},
		CreatedAt: now,
	}
	if prev, ok := m.roles.Get(cfg.ID); ok {
		next = *prev
	}

	next.Path = path
	next.AssumeRolePolicyDoc = string(raw)
	next.UpdatedAt = now

	m.roles.Set(cfg.ID, &next)

	return toRoleDefinition(&next)
}

func newRoleDefinitionDoc(cfg *driver.AzureRoleDefinitionConfig) *roleDefinitionDoc {
	doc := &roleDefinitionDoc{
		RoleName:         cfg.RoleName,
		Description:      cfg.Description,
		Type:             cmp.Or(cfg.Type, customRoleType),
		AssignableScopes: cfg.AssignableScopes,
	}

	if len(doc.AssignableScopes) == 0 {
		doc.AssignableScopes = []string{driver.CanonicalScope(cfg.Scope)}
	}

	for _, p := range cfg.Permissions {
		doc.Permissions = append(doc.Permissions, rolePermissionDoc(p))
	}

	return doc
}

// checkRoleNameLocked refuses roleName when a built-in role or a custom role
// other than id has it, compared case-insensitively. A role updated under its
// own id may keep its name.
func (m *Mock) checkRoleNameLocked(id, roleName string) error {
	if roleName == "" {
		return nil
	}

	builtIn := slices.ContainsFunc(builtinroles.List(), func(b driver.AzureRoleDefinition) bool {
		return strings.EqualFold(b.RoleName, roleName)
	})

	if builtIn || m.roles.Any(func(key string, r *roleData) bool {
		if key == id {
			return false
		}

		def, err := toRoleDefinition(r)

		return err == nil && strings.EqualFold(def.RoleName, roleName)
	}) {
		return cerrors.NewReason(cerrors.AlreadyExists, driver.AzureReasonRoleNameTaken,
			"A custom role with the same name already exists in the tenant: "+roleName)
	}

	return nil
}

func builtInReadOnly(id, verb string) error {
	return cerrors.NewReasonf(cerrors.FailedPrecondition, driver.AzureReasonRoleDefinitionBuiltIn,
		"the role definition %s is a built-in role and cannot be %s", id, verb)
}

// checkAssignableScopes refuses the scopes Azure refuses in a custom role: the
// root "/", a wildcard, or anything that is not a management group,
// subscription, resource group or resource id.
func checkAssignableScopes(at string, scopes []string) error {
	bad := slices.DeleteFunc(slices.Clone(scopes), validAssignableScope)
	if len(bad) == 0 {
		return nil
	}

	return cerrors.NewReason(cerrors.PermissionDenied, driver.AzureReasonAssignableScopeInvalid,
		"The client has permission to perform action 'Microsoft.Authorization/roleDefinitions/write' on scope '"+at+
			"'; however, it does not have permission to perform action 'Microsoft.Authorization/roleDefinitions/write' "+
			"on the linked scope(s) '"+strings.Join(bad, ",")+"' or the linked scope(s) are invalid.")
}

func validAssignableScope(s string) bool {
	if strings.Contains(s, "*") {
		return false
	}

	lower := strings.ToLower(s)

	for _, prefix := range []string{"/subscriptions/", managementGroupScopePrefix} {
		if name, ok := strings.CutPrefix(lower, prefix); ok {
			first, _, _ := strings.Cut(name, "/")
			return first != ""
		}
	}

	return false
}

// GetRoleDefinition returns the role definition with the given id. Built-in
// roles exist at every scope; their ID is rooted at the subscription when
// read at or below one, and at "/" otherwise.
func (m *Mock) GetRoleDefinition(_ context.Context, at, id string) (*driver.AzureRoleDefinition, error) {
	def, err := m.roleDefinition(id)
	if err == nil && def.Scope == "" {
		def.Scope = builtInScopePrefix(at)
	}

	return def, err
}

// builtInScopePrefix is the scope a built-in role definition is rooted at
// when read at at: "/subscriptions/{id}" for a scope at or below that
// subscription, "/" for every other scope (tenant root, management group).
// The subscription id is normalized to lower case because ARM scope segments
// compare case-insensitively.
func builtInScopePrefix(at string) string {
	parts := strings.Split(strings.Trim(driver.CanonicalScope(at), "/"), "/")
	if len(parts) >= 2 && parts[1] != "" && strings.EqualFold(parts[0], "subscriptions") {
		return "/subscriptions/" + strings.ToLower(parts[1])
	}

	return "/"
}

// roleDefinition returns the definition with the given id; a built-in one has
// no Scope. A stored role whose document is not a role definition is Internal.
func (m *Mock) roleDefinition(id string) (*driver.AzureRoleDefinition, error) {
	if b, ok := builtInRole(id); ok {
		return b, nil
	}

	r, ok := m.roles.Get(id)
	if !ok {
		return nil, roleDefinitionNotFound(cerrors.NotFound, id)
	}

	return toRoleDefinition(r)
}

func builtInRole(id string) (*driver.AzureRoleDefinition, bool) {
	all := builtinroles.List()

	i := slices.IndexFunc(all, func(b driver.AzureRoleDefinition) bool { return strings.EqualFold(b.ID, id) })
	if i < 0 {
		return nil, false
	}

	return &all[i], true
}

// roleDefinitionNotFound is Azure's answer for an unknown role definition:
// NotFound when it is read, InvalidArgument when an assignment names it.
func roleDefinitionNotFound(code cerrors.Code, id string) error {
	return cerrors.NewReasonf(code, driver.AzureReasonRoleDefinitionNotFound,
		"The specified role definition with ID '%s' does not exist.", id)
}

// ListRoleDefinitions returns the role definitions available at scope at: the
// built-in roles, then the custom roles written at at or at one of its
// ancestors ("applicable at scope and above", MS Learn:
// rest/api/authorization/role-definitions/list). A role written below at is
// left out. The tenant root lists every role.
func (m *Mock) ListRoleDefinitions(
	_ context.Context, at string, filter driver.AzureRoleDefinitionFilter,
) ([]driver.AzureRoleDefinition, error) {
	at = driver.CanonicalScope(at)

	out := builtinroles.List()
	for i := range out {
		out[i].Scope = builtInScopePrefix(at)
	}

	for _, r := range m.roles.SortedValues() {
		if path := driver.CanonicalScope(r.Path); at != "/" && !scope.IDAtOrBelow(at, path) {
			continue
		}

		// A stored role whose document is not a role definition is not listed.
		if def, err := toRoleDefinition(r); err == nil {
			out = append(out, *def)
		}
	}

	return slices.DeleteFunc(out, func(d driver.AzureRoleDefinition) bool { return !filterMatches(&filter, &d) }), nil
}

func filterMatches(f *driver.AzureRoleDefinitionFilter, d *driver.AzureRoleDefinition) bool {
	return (f.RoleName == "" || strings.EqualFold(f.RoleName, d.RoleName)) &&
		(f.Type == "" || strings.EqualFold(f.Type, d.Type))
}

// DeleteRoleDefinition removes the custom role and returns it. Azure keeps a
// built-in role and a role that role assignments still use.
func (m *Mock) DeleteRoleDefinition(ctx context.Context, id string) (_ *driver.AzureRoleDefinition, err error) {
	defer m.Extensions().DeletedID(ctx, &err, id)

	if _, ok := builtInRole(id); ok {
		return nil, builtInReadOnly(id, "deleted")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	r, ok := m.roles.Get(id)
	if !ok {
		return nil, roleDefinitionNotFound(cerrors.NotFound, id)
	}

	if len(m.assignmentsOfRoleLocked(id)) > 0 {
		return nil, cerrors.NewReason(cerrors.FailedPrecondition, driver.AzureReasonRoleDefinitionInUse,
			"There are existing role assignments referencing role.")
	}

	def, err := toRoleDefinition(r)
	if err != nil {
		return nil, err
	}

	m.deleteRoleLocked(id)

	return def, nil
}

// checkAssignable refuses a role assignment at scope at when the role
// definition it names does not exist, or when none of the definition's
// assignable scopes covers at.
func (m *Mock) checkAssignable(roleDefinitionID, at string) error {
	id := roleAssignmentGUID(roleDefinitionID)

	def, err := m.roleDefinition(id)
	if err != nil {
		return roleDefinitionNotFound(cerrors.InvalidArgument, id)
	}

	if !slices.ContainsFunc(def.AssignableScopes, func(s string) bool { return scopeCovers(s, at) }) {
		return cerrors.NewReasonf(cerrors.InvalidArgument, driver.AzureReasonRoleNotAssignable,
			"The role %s is not available for assignment at the requested scope.", def.RoleName)
	}

	return nil
}

// scopeCovers reports whether a role assignable at assignable may be assigned
// at at. The root "/" (built-in roles) covers everything. A management group
// does too: CloudEmu does not model which subscriptions sit under which
// group, so it cannot tell a scope outside the group from one inside it.
func scopeCovers(assignable, at string) bool {
	assignable = driver.CanonicalScope(assignable)

	return strings.HasPrefix(strings.ToLower(assignable), managementGroupScopePrefix) || scope.IDAtOrBelow(at, assignable)
}

// toRoleDefinition reads a stored role as a role definition. A role created
// through the portable CreateRole has no ARM properties; it is a custom role
// assignable where it was written.
func toRoleDefinition(r *roleData) (*driver.AzureRoleDefinition, error) {
	var doc roleDefinitionDoc

	if r.AssumeRolePolicyDoc != "" {
		if err := json.Unmarshal([]byte(r.AssumeRolePolicyDoc), &doc); err != nil {
			return nil, cerrors.Newf(cerrors.Internal, "could not decode stored role definition: %v", err)
		}
	}

	def := &driver.AzureRoleDefinition{
		ID:               r.Name,
		Scope:            driver.CanonicalScope(r.Path),
		RoleName:         doc.RoleName,
		Description:      doc.Description,
		Type:             cmp.Or(doc.Type, customRoleType),
		AssignableScopes: doc.AssignableScopes,
		CreatedOn:        r.CreatedAt,
		UpdatedOn:        cmp.Or(r.UpdatedAt, r.CreatedAt),
	}

	if len(def.AssignableScopes) == 0 {
		def.AssignableScopes = []string{def.Scope}
	}

	for _, p := range doc.Permissions {
		def.Permissions = append(def.Permissions, driver.AzureRolePermission(p))
	}

	return def, nil
}
