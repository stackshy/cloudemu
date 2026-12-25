package iam

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	azureiam "github.com/stackshy/cloudemu/v2/providers/azure/iam"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

const (
	maxBodyBytes = 1 << 20

	// managementGroupScopePrefix starts every management group id (lower case).
	managementGroupScopePrefix = "/providers/microsoft.management/managementgroups/"
)

// --- Role Definitions ---

// serveRoleDefinitions dispatches PUT/GET/DELETE by verb. id is "" for a
// collection (list) request.
func (h *Handler) serveRoleDefinitions(w http.ResponseWriter, r *http.Request, scope, id string) {
	switch r.Method {
	case http.MethodPut:
		if id == "" {
			writeARMError(w, http.StatusMethodNotAllowed, "MethodNotAllowed",
				"PUT requires a role definition id")
			return
		}

		h.createOrUpdateRoleDefinition(w, r, scope, id)
	case http.MethodGet:
		if id == "" {
			h.listRoleDefinitions(w, r, scope)
			return
		}

		h.getRoleDefinition(w, r, scope, id)
	case http.MethodDelete:
		if id == "" {
			writeARMError(w, http.StatusMethodNotAllowed, "MethodNotAllowed",
				"DELETE requires a role definition id")
			return
		}

		h.deleteRoleDefinition(w, r, id)
	default:
		writeARMError(w, http.StatusMethodNotAllowed, "MethodNotAllowed",
			"unsupported verb on roleDefinitions: "+r.Method)
	}
}

func (h *Handler) createOrUpdateRoleDefinition(
	w http.ResponseWriter, r *http.Request, scope, id string,
) {
	var in createOrUpdateRoleDefinitionInput
	if !decodeJSONBody(w, r, &in) {
		return
	}

	// Built-in role GUIDs are reserved and immutable: a PUT that reuses one as
	// the {id} must not silently create a colliding custom role. Real Azure
	// rejects the write with 409 RoleDefinitionUpdateConflict, mirroring the
	// guard roleDefinitionExists relies on for assignments.
	if _, ok := h.builtins[id]; ok {
		writeARMError(w, http.StatusConflict, "RoleDefinitionUpdateConflict",
			"the role definition "+id+" is a built-in role and cannot be modified")
		return
	}

	props := in.Properties
	if props.Type == "" {
		props.Type = "CustomRole"
	}

	if len(props.AssignableScopes) == 0 {
		props.AssignableScopes = []string{scope}
	}

	if h.rejectInvalidAssignableScopes(w, scope, props.AssignableScopes) {
		return
	}

	h.defMu.Lock()
	defer h.defMu.Unlock()

	if h.rejectTakenRoleName(r.Context(), w, id, props.RoleName) {
		return
	}

	// updatedOn is the provider's write time, overlaid on read. Preserve the
	// original createdOn across updates: a PUT to an existing role definition is
	// an update, and real Azure keeps the first-create timestamp in
	// properties.createdOn while advancing updatedOn. A fresh create leaves it
	// empty, so reads take the write time.
	props.UpdatedOn = ""
	props.CreatedOn = h.priorCreatedOn(r.Context(), id)

	propsJSON, err := json.Marshal(props)
	if err != nil {
		writeARMError(w, http.StatusInternalServerError, "InternalError",
			"could not encode role definition properties: "+err.Error())
		return
	}

	// Upsert: try create first, fall back to delete+create on AlreadyExists
	// so subsequent PUTs to the same id behave as updates per ARM semantics.
	//
	// Caveat: the delete+create dance is not atomic; a concurrent reader
	// between the two driver calls observes NotFound. The driver lacks an
	// Update entry point, so this is the simplest workaround. Real ARM does
	// an atomic upsert.
	//
	// Status code: armauthorization roleDefinitions.CreateOrUpdate models
	// only 201 Created as success (per the Azure REST API spec for this
	// specific endpoint, unlike e.g. managedClusters which returns 200 on
	// update). So we always return 201 regardless of create-vs-update.
	info, err := h.upsertRole(r.Context(), scope, id, string(propsJSON))
	if err != nil {
		writeCErr(w, err)
		return
	}

	overlayRoleTimes(&props, info)

	writeARMJSON(w, http.StatusCreated,
		buildRoleDefinitionEnvelope(scope, id, &props))
}

// upsertRole creates the role, replacing an existing one stored under the same
// id (see the caveat on createOrUpdateRoleDefinition).
func (h *Handler) upsertRole(ctx context.Context, scope, id, propsJSON string) (*iamdriver.RoleInfo, error) {
	cfg := iamdriver.RoleConfig{Name: id, AssumeRolePolicyDoc: propsJSON, Path: scope}

	info, err := h.iam.CreateRole(ctx, cfg)
	if err == nil || !cerrors.IsAlreadyExists(err) {
		return info, err
	}

	if delErr := h.iam.DeleteRole(ctx, id); delErr != nil {
		return nil, delErr
	}

	return h.iam.CreateRole(ctx, cfg)
}

// priorCreatedOn returns the createdOn timestamp of an already-stored role
// definition with the given id, or "" when there is no prior definition. This
// keeps the first-create timestamp stable across subsequent update PUTs.
func (h *Handler) priorCreatedOn(ctx context.Context, id string) string {
	existing, err := h.iam.GetRole(ctx, id)
	if err != nil {
		return ""
	}

	prior, perr := roleProperties(existing)
	if perr != nil {
		return ""
	}

	return prior.CreatedOn
}

func (h *Handler) getRoleDefinition(w http.ResponseWriter, r *http.Request, scope, id string) {
	// Built-in roles resolve by their fixed GUID at any scope, and are echoed
	// back rooted at the caller's requested scope (real Azure returns the id at
	// the scope you queried).
	if props, ok := h.builtins[id]; ok {
		writeARMJSON(w, http.StatusOK, buildRoleDefinitionEnvelope(scope, id, &props))
		return
	}

	role, err := h.iam.GetRole(r.Context(), id)
	if err != nil {
		if cerrors.IsNotFound(err) {
			writeARMError(w, http.StatusNotFound, "RoleDefinitionDoesNotExist",
				"The specified role definition with ID '"+id+"' does not exist.")
			return
		}

		writeCErr(w, err)

		return
	}

	scope = normalizeScope(role.Path)

	props, perr := roleProperties(role)
	if perr != nil {
		writeARMError(w, http.StatusInternalServerError, "InternalError",
			"could not decode stored role definition: "+perr.Error())
		return
	}

	writeARMJSON(w, http.StatusOK, buildRoleDefinitionEnvelope(scope, id, &props))
}

func (h *Handler) listRoleDefinitions(w http.ResponseWriter, r *http.Request, scope string) {
	roles, err := h.iam.ListRoles(r.Context())
	if err != nil {
		writeCErr(w, err)
		return
	}

	filter := parseRoleDefinitionFilter(r.URL.Query().Get("$filter"))
	out := roleDefinitionList{Value: make([]roleDefinitionEnvelope, 0, len(roles)+len(h.builtins))}

	// Built-in roles are assignable at every scope, so they appear in a list at
	// any scope, rooted at the caller's requested scope, matching real Azure.
	for _, id := range slices.Sorted(maps.Keys(h.builtins)) {
		props := h.builtins[id]
		if !filter.matches(&props) {
			continue
		}

		out.Value = append(out.Value,
			buildRoleDefinitionEnvelope(scope, id, &props))
	}

	for i := range roles {
		role := &roles[i]
		if !scopeMatches(scope, normalizeScope(role.Path)) {
			continue
		}

		props, perr := roleProperties(role)
		if perr != nil || !filter.matches(&props) {
			continue
		}

		out.Value = append(out.Value,
			buildRoleDefinitionEnvelope(normalizeScope(role.Path), role.Name, &props))
	}

	writeARMJSON(w, http.StatusOK, out)
}

// deleteRoleDefinition deletes the role and echoes back the prior resource,
// matching real Azure semantics (the SDK's RoleDefinitionsClientDeleteResponse
// carries a RoleDefinition body).
func (h *Handler) deleteRoleDefinition(w http.ResponseWriter, r *http.Request, id string) {
	// Built-in roles are platform-managed and cannot be deleted: real Azure
	// rejects the DELETE with a built-in-protection conflict rather than the
	// 404 the driver would surface for an unknown custom-role GUID.
	if _, ok := h.builtins[id]; ok {
		writeARMError(w, http.StatusConflict, "RoleDefinitionUpdateConflict",
			"the role definition "+id+" is a built-in role and cannot be deleted")
		return
	}

	role, err := h.iam.GetRole(r.Context(), id)
	if err != nil {
		// Real Azure answers 204 for a definition that is already gone.
		if cerrors.IsNotFound(err) {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		writeCErr(w, err)

		return
	}

	// Referential integrity: real Azure rejects deleting a role definition
	// that active role assignments still reference (RoleDefinitionHasAssignments),
	// rather than leaving those assignments dangling.
	inUse, err := h.iam.RoleAssignmentsForRoleDefinition(r.Context(), id)
	if err != nil {
		writeCErr(w, err)
		return
	}

	if len(inUse) > 0 {
		writeARMError(w, http.StatusConflict, "RoleDefinitionHasAssignments",
			"There are existing role assignments referencing role.")

		return
	}

	priorScope := normalizeScope(role.Path)

	priorProps, perr := roleProperties(role)
	if perr != nil {
		writeARMError(w, http.StatusInternalServerError, "InternalError",
			"could not decode stored role definition: "+perr.Error())
		return
	}

	if err := h.iam.DeleteRole(r.Context(), id); err != nil {
		writeCErr(w, err)
		return
	}

	writeARMJSON(w, http.StatusOK,
		buildRoleDefinitionEnvelope(priorScope, id, &priorProps))
}

// --- Role Assignments ---

func (h *Handler) serveRoleAssignments(w http.ResponseWriter, r *http.Request, scope, id string) {
	switch r.Method {
	case http.MethodPut:
		if id == "" {
			writeARMError(w, http.StatusMethodNotAllowed, "MethodNotAllowed",
				"PUT requires a role assignment id")
			return
		}

		h.createRoleAssignment(w, r, scope, id)
	case http.MethodGet:
		if id == "" {
			h.listRoleAssignments(w, r, scope)
			return
		}

		h.getRoleAssignment(w, r, scope, id)
	case http.MethodDelete:
		if id == "" {
			writeARMError(w, http.StatusMethodNotAllowed, "MethodNotAllowed",
				"DELETE requires a role assignment id")
			return
		}

		h.deleteRoleAssignment(w, r, scope, id)
	default:
		writeARMError(w, http.StatusMethodNotAllowed, "MethodNotAllowed",
			"unsupported verb on roleAssignments: "+r.Method)
	}
}

func (h *Handler) createRoleAssignment(
	w http.ResponseWriter, r *http.Request, scope, id string,
) {
	if !azureiam.IsGUID(id) {
		writeARMError(w, http.StatusBadRequest, "InvalidRoleAssignmentId",
			"The role assignment ID '"+id+"' is not valid. The role assignment ID must be a GUID.")
		return
	}

	var in createRoleAssignmentInput
	if !decodeJSONBody(w, r, &in) {
		return
	}

	props := in.Properties

	if props.RoleDefinitionID == "" {
		writeARMError(w, http.StatusBadRequest, "MissingProperty",
			"properties.roleDefinitionId is required")
		return
	}

	if props.PrincipalID == "" {
		writeARMError(w, http.StatusBadRequest, "MissingProperty",
			"properties.principalId is required")
		return
	}

	// properties.scope is read-only: the URL decides where the assignment lives.
	props.Scope = scope

	if identity, group, missing := h.scopeResourceMissing(r, scope); missing {
		writeARMError(w, http.StatusNotFound, "ResourceNotFound", scopeNotFoundMessage(identity, group))
		return
	}

	if !h.checkAssignableRole(r.Context(), w, props.RoleDefinitionID, scope) {
		return
	}

	info, created, err := h.iam.PutRoleAssignment(r.Context(), &azureiam.RoleAssignmentConfig{
		ID:                                 id,
		RoleDefinitionID:                   props.RoleDefinitionID,
		PrincipalID:                        props.PrincipalID,
		PrincipalType:                      props.PrincipalType,
		Scope:                              props.Scope,
		Description:                        props.Description,
		Condition:                          props.Condition,
		ConditionVersion:                   props.ConditionVersion,
		DelegatedManagedIdentityResourceID: props.DelegatedManagedIdentityResourceID,
	})
	if err != nil {
		writeRoleAssignmentPutErr(w, err)
		return
	}

	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}

	writeARMJSON(w, status, buildRoleAssignmentEnvelope(info))
}

// checkAssignableRole answers the error and returns false when the referenced
// role definition does not exist (400 RoleDefinitionDoesNotExist) or may not
// be assigned at scope because no assignableScopes entry covers it (400
// RoleAssignmentScopeNotAssignableToRoleDefinition).
func (h *Handler) checkAssignableRole(ctx context.Context, w http.ResponseWriter, roleDefinitionID, scope string) bool {
	props, ok := h.lookupRoleDefinition(ctx, roleDefinitionID)
	if !ok {
		writeARMError(w, http.StatusBadRequest, "RoleDefinitionDoesNotExist",
			"The specified role definition with ID '"+roleDefinitionGUID(roleDefinitionID)+"' does not exist.")
		return false
	}

	if !assignableAt(props.AssignableScopes, scope) {
		writeARMError(w, http.StatusBadRequest, "RoleAssignmentScopeNotAssignableToRoleDefinition",
			"The role "+props.RoleName+" is not available for assignment at the requested scope.")
		return false
	}

	return true
}

// assignableAt reports whether scope is one of assignableScopes or lies below
// one of them. The root scope "/" (built-ins) covers everything. A management
// group covers any scope: CloudEmu does not model which subscriptions sit
// under which group, so it cannot tell a scope outside the group from one
// inside it.
func assignableAt(assignableScopes []string, scope string) bool {
	for _, s := range assignableScopes {
		s = normalizeScope(s)
		if s == "/" || isManagementGroupScope(s) || scopeAtOrBelow(scope, s) {
			return true
		}
	}

	return false
}

// isManagementGroupScope reports whether scope is a management group id.
func isManagementGroupScope(scope string) bool {
	return strings.HasPrefix(strings.ToLower(scope), managementGroupScopePrefix)
}

func writeRoleAssignmentPutErr(w http.ResponseWriter, err error) {
	switch {
	case cerrors.IsAlreadyExists(err):
		writeARMError(w, http.StatusConflict, "RoleAssignmentExists", cerrors.Message(err))
	case cerrors.IsFailedPrecondition(err):
		writeARMError(w, http.StatusBadRequest, "RoleAssignmentUpdateNotPermitted", cerrors.Message(err))
	default:
		writeCErr(w, err)
	}
}

// findRoleAssignment returns the assignment named id when it lives at scope.
// Role assignments are addressed by scope and name, so the same name asked
// for at another scope is not found.
func (h *Handler) findRoleAssignment(ctx context.Context, scope, id string) (*azureiam.RoleAssignmentInfo, bool) {
	info, err := h.iam.GetRoleAssignment(ctx, id)
	if err != nil || !strings.EqualFold(normalizeScope(info.Scope), scope) {
		return nil, false
	}

	return info, true
}

func (h *Handler) getRoleAssignment(w http.ResponseWriter, r *http.Request, scope, id string) {
	info, ok := h.findRoleAssignment(r.Context(), scope, id)
	if !ok {
		writeARMError(w, http.StatusNotFound, "RoleAssignmentNotFound",
			"The role assignment '"+id+"' is not found.")
		return
	}

	writeARMJSON(w, http.StatusOK, buildRoleAssignmentEnvelope(info))
}

// listRoleAssignments answers GET at collection scope with the documented
// $filter modes (rest/api/authorization/role-assignments/list-for-scope):
//
//   - no filter: assignments at, above or below the scope;
//   - atScope(): assignments at or above the scope;
//   - principalId eq '{id}' or assignedTo('{id}'): that principal's
//     assignments at, above or below the scope (cloudemu has no groups, so
//     assignedTo matches the principal itself).
func (h *Handler) listRoleAssignments(w http.ResponseWriter, r *http.Request, scope string) {
	filter := parseRoleAssignmentFilter(r.URL.Query().Get("$filter"))

	items, err := h.iam.ListRoleAssignments(r.Context())
	if err != nil {
		writeCErr(w, err)
		return
	}

	out := roleAssignmentList{Value: make([]roleAssignmentEnvelope, 0, len(items))}

	for i := range items {
		info := &items[i]

		if filter.matches(scope, info) {
			out.Value = append(out.Value, buildRoleAssignmentEnvelope(info))
		}
	}

	writeARMJSON(w, http.StatusOK, out)
}

func (h *Handler) deleteRoleAssignment(w http.ResponseWriter, r *http.Request, scope, id string) {
	// Real Azure answers 204 for an assignment that is not there.
	if _, ok := h.findRoleAssignment(r.Context(), scope, id); !ok {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	info, err := h.iam.DeleteRoleAssignment(r.Context(), id)
	if err != nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	writeARMJSON(w, http.StatusOK, buildRoleAssignmentEnvelope(info))
}

// buildRoleAssignmentEnvelope returns the ARM JSON envelope for a single role
// assignment, rooted at the scope it was created at.
func buildRoleAssignmentEnvelope(info *azureiam.RoleAssignmentInfo) roleAssignmentEnvelope {
	scope := normalizeScope(info.Scope)

	return roleAssignmentEnvelope{
		ID:   strings.TrimSuffix(scope, "/") + providerSegmentCanonical + roleAssignmentsCanonical + "/" + info.ID,
		Name: info.ID,
		Type: typeRoleAssignment,
		Properties: roleAssignmentProperties{
			RoleDefinitionID:                   info.RoleDefinitionID,
			PrincipalID:                        info.PrincipalID,
			PrincipalType:                      info.PrincipalType,
			Scope:                              scope,
			Description:                        info.Description,
			Condition:                          info.Condition,
			ConditionVersion:                   info.ConditionVersion,
			DelegatedManagedIdentityResourceID: info.DelegatedManagedIdentityResourceID,
			CreatedOn:                          info.CreatedOn,
			UpdatedOn:                          info.UpdatedOn,
		},
	}
}

// roleAssignmentFilter is the parsed roleAssignments $filter: atScope() and/or
// principalId eq '{id}' / assignedTo('{id}').
type roleAssignmentFilter struct {
	atScope     bool
	principalID string
}

func parseRoleAssignmentFilter(raw string) roleAssignmentFilter {
	var filter roleAssignmentFilter

	for _, clause := range splitODataAnd(raw) {
		clause = strings.TrimSpace(clause)
		lower := strings.ToLower(clause)

		switch {
		case lower == "atscope()":
			filter.atScope = true
		case strings.HasPrefix(lower, "principalid eq "):
			filter.principalID = trimODataString(clause[len("principalId eq "):])
		case strings.HasPrefix(lower, "assignedto(") && strings.HasSuffix(lower, ")"):
			filter.principalID = trimODataString(clause[len("assignedTo(") : len(clause)-1])
		}
	}

	return filter
}

func (f roleAssignmentFilter) matches(scope string, info *azureiam.RoleAssignmentInfo) bool {
	if f.principalID != "" && !strings.EqualFold(info.PrincipalID, f.principalID) {
		return false
	}

	stored := normalizeScope(info.Scope)

	if f.atScope {
		return scopeAtOrBelow(scope, stored)
	}

	return scopeAtOrBelow(scope, stored) || scopeAtOrBelow(stored, scope)
}

// scopeAtOrBelow reports whether scope equals ancestor or lies below it,
// comparing case-insensitively as ARM ids do. The root "/" or an empty
// ancestor contains every scope.
func scopeAtOrBelow(scope, ancestor string) bool {
	ancestor = strings.TrimSuffix(ancestor, "/")
	if ancestor == "" {
		return true
	}

	return strings.EqualFold(scope, ancestor) ||
		(len(scope) > len(ancestor) && strings.EqualFold(scope[:len(ancestor)], ancestor) && scope[len(ancestor)] == '/')
}

// roleDefinitionFilter is the parsed subset of a roleDefinitions $filter that
// cloudemu supports: roleName eq '{name}' (what azurerm sends to resolve
// role_definition_name) and type eq 'BuiltInRole'|'CustomRole', combinable
// with "and". Both compare case-insensitively, as real Azure does.
type roleDefinitionFilter struct {
	roleName string
	roleType string
}

func parseRoleDefinitionFilter(raw string) roleDefinitionFilter {
	var filter roleDefinitionFilter

	for _, clause := range splitODataAnd(raw) {
		clause = strings.TrimSpace(clause)
		lower := strings.ToLower(clause)

		switch {
		case strings.HasPrefix(lower, "rolename eq "):
			filter.roleName = trimODataString(clause[len("roleName eq "):])
		case strings.HasPrefix(lower, "type eq "):
			filter.roleType = trimODataString(clause[len("type eq "):])
		}
	}

	return filter
}

func (f roleDefinitionFilter) matches(props *roleDefinitionProperties) bool {
	if f.roleName != "" && !strings.EqualFold(f.roleName, props.RoleName) {
		return false
	}

	return f.roleType == "" || strings.EqualFold(f.roleType, props.Type)
}

// splitODataAnd splits a $filter on its "and" combinators, ignoring any
// " and " inside a single-quoted string literal (a role name such as
// 'Reader and Data Access'). An escaped quote (two single quotes) inside a
// literal toggles the quote state twice, so escapes need no special case.
func splitODataAnd(raw string) []string {
	const sep = " and "

	var (
		clauses []string
		start   int
		quoted  bool
	)

	for i := 0; i < len(raw); i++ {
		switch {
		case raw[i] == '\'':
			quoted = !quoted
		case !quoted && i+len(sep) <= len(raw) && strings.EqualFold(raw[i:i+len(sep)], sep):
			clauses = append(clauses, raw[start:i])
			start = i + len(sep)
			i += len(sep) - 1
		}
	}

	return append(clauses, raw[start:])
}

// trimODataString strips the single or double quotes an OData string literal
// ('...' or "...") is wrapped in and unescapes each pair of single quotes
// inside a single-quoted literal to one.
func trimODataString(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		return strings.ReplaceAll(s[1:len(s)-1], "''", "'")
	}

	return strings.Trim(s, `'"`)
}

// --- helpers ---

// buildRoleDefinitionEnvelope returns the ARM JSON envelope for a single
// role definition. props is passed by pointer because the struct is wider
// than the gocritic hugeParam threshold; the function dereferences once.
func buildRoleDefinitionEnvelope(
	scope, id string, props *roleDefinitionProperties,
) roleDefinitionEnvelope {
	// The tenant root scope "/" yields "/providers/...", not "//providers/...".
	scope = strings.TrimSuffix(scope, "/")

	return roleDefinitionEnvelope{
		ID:         scope + providerSegmentCanonical + roleDefinitionsCanonical + "/" + id,
		Name:       id,
		Type:       typeRoleDefinition,
		Properties: *props,
	}
}

// lookupRoleDefinition returns the properties of the role definition that
// roleDefinitionID references: a seeded built-in or a driver-backed custom
// role. The id may be relative
// ("/providers/Microsoft.Authorization/roleDefinitions/{guid}") or fully
// scope-qualified; only the trailing GUID segment identifies the definition.
func (h *Handler) lookupRoleDefinition(ctx context.Context, roleDefinitionID string) (roleDefinitionProperties, bool) {
	guid := roleDefinitionGUID(roleDefinitionID)
	if guid == "" {
		return roleDefinitionProperties{}, false
	}

	if props, ok := h.builtins[guid]; ok {
		return props, true
	}

	role, err := h.iam.GetRole(ctx, guid)
	if err != nil {
		return roleDefinitionProperties{}, false
	}

	props, err := roleProperties(role)
	if err != nil {
		return roleDefinitionProperties{}, false
	}

	if len(props.AssignableScopes) == 0 {
		props.AssignableScopes = []string{normalizeScope(role.Path)}
	}

	return props, true
}

// roleDefinitionGUID returns the trailing GUID segment of a roleDefinitionId,
// i.e. everything after the final "/". A bare id with no slash is returned
// unchanged.
func roleDefinitionGUID(roleDefinitionID string) string {
	trimmed := strings.TrimRight(roleDefinitionID, "/")
	if idx := strings.LastIndex(trimmed, "/"); idx >= 0 {
		return trimmed[idx+1:]
	}

	return trimmed
}

// roleProperties extracts the properties JSON we stashed in
// AssumeRolePolicyDoc during create, with the provider's write time as
// updatedOn. Empty doc returns a properties struct with only the times so
// listing pre-existing driver roles (created via the portable API rather than
// this handler) doesn't surface as an error.
func roleProperties(role *iamdriver.RoleInfo) (roleDefinitionProperties, error) {
	var props roleDefinitionProperties

	if role.AssumeRolePolicyDoc != "" {
		if err := json.Unmarshal([]byte(role.AssumeRolePolicyDoc), &props); err != nil {
			return roleDefinitionProperties{}, err
		}
	}

	overlayRoleTimes(&props, role)

	return props, nil
}

// overlayRoleTimes sets updatedOn to the role's provider write time, and
// createdOn to it when the stored definition has none (a first create). A role
// from an older snapshot has no write time and keeps its stored times.
func overlayRoleTimes(props *roleDefinitionProperties, role *iamdriver.RoleInfo) {
	if role.CreatedAt == "" {
		return
	}

	props.UpdatedOn = role.CreatedAt

	if props.CreatedOn == "" {
		props.CreatedOn = role.CreatedAt
	}
}

// scopeMatches returns true when a stored role's scope is acceptable for a
// query scope. Empty query returns everything (azure SDK calls this with no
// scope for "list all in subscription"). Real Azure's RoleDefinitions List
// returns definitions "applicable at scope and above" (MS Learn:
// rest/api/authorization/role-definitions/list): the query scope itself or
// one of its ancestors (management group / subscription / resource group),
// never a definition scoped only to a descendant resource; that requires
// the separate atScopeAndBelow $filter, which we don't model.
func scopeMatches(query, stored string) bool {
	if query == "" || query == "/" {
		return true
	}

	if stored == "" || query == stored {
		return true
	}

	return strings.HasPrefix(query, stored+"/")
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	defer func() { _ = r.Body.Close() }()

	raw, err := io.ReadAll(r.Body)
	if err != nil {
		writeARMError(w, http.StatusBadRequest, "InvalidBody",
			"could not read request body: "+err.Error())
		return false
	}

	if len(raw) == 0 {
		writeARMError(w, http.StatusBadRequest, "InvalidBody", "empty request body")
		return false
	}

	if err := json.Unmarshal(raw, v); err != nil {
		writeARMError(w, http.StatusBadRequest, "InvalidBody",
			"could not parse JSON body: "+err.Error())
		return false
	}

	return true
}

// writeCErr maps canonical cloudemu errors to ARM JSON error responses.
func writeCErr(w http.ResponseWriter, err error) {
	switch {
	case cerrors.IsNotFound(err):
		writeARMError(w, http.StatusNotFound, "ResourceNotFound", cerrors.Message(err))
	case cerrors.IsAlreadyExists(err):
		writeARMError(w, http.StatusConflict, "ResourceAlreadyExists", cerrors.Message(err))
	case cerrors.IsInvalidArgument(err):
		writeARMError(w, http.StatusBadRequest, "InvalidArgument", cerrors.Message(err))
	default:
		writeARMError(w, http.StatusInternalServerError, "InternalError", cerrors.Message(err))
	}
}

// rejectTakenRoleName answers 409 RoleDefinitionWithSameNameExists and returns
// true when roleName belongs to a different role definition.
func (h *Handler) rejectTakenRoleName(ctx context.Context, w http.ResponseWriter, id, roleName string) bool {
	if !h.roleNameTaken(ctx, id, roleName) {
		return false
	}

	writeARMError(w, http.StatusConflict, "RoleDefinitionWithSameNameExists",
		"A custom role with the same name already exists in the tenant: "+roleName)

	return true
}

// roleNameTaken reports whether another role definition (a built-in, or a
// custom role under a different id) already carries roleName. Real Azure keeps
// role names unique across the tenant, compared case-insensitively; a role
// updated under its own id may keep its name.
func (h *Handler) roleNameTaken(ctx context.Context, id, roleName string) bool {
	if roleName == "" {
		return false
	}

	for bid := range h.builtins {
		props := h.builtins[bid]
		if strings.EqualFold(props.RoleName, roleName) {
			return true
		}
	}

	roles, err := h.iam.ListRoles(ctx)
	if err != nil {
		return false
	}

	for i := range roles {
		if roles[i].Name == id {
			continue
		}

		if props, perr := roleProperties(&roles[i]); perr == nil && strings.EqualFold(props.RoleName, roleName) {
			return true
		}
	}

	return false
}

// rejectInvalidAssignableScopes answers 403 LinkedAuthorizationFailed and
// returns true when a custom role lists an assignable scope Azure refuses: the
// root "/", a wildcard, or anything that is not a management group,
// subscription, resource group or resource id.
func (*Handler) rejectInvalidAssignableScopes(w http.ResponseWriter, scope string, scopes []string) bool {
	var bad []string

	for _, s := range scopes {
		if !validAssignableScope(s) {
			bad = append(bad, s)
		}
	}

	if len(bad) == 0 {
		return false
	}

	writeARMError(w, http.StatusForbidden, "LinkedAuthorizationFailed",
		"The client has permission to perform action 'Microsoft.Authorization/roleDefinitions/write' on scope '"+scope+
			"'; however, it does not have permission to perform action 'Microsoft.Authorization/roleDefinitions/write' "+
			"on the linked scope(s) '"+strings.Join(bad, ",")+"' or the linked scope(s) are invalid.")

	return true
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
