package iam

import (
	"cmp"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const maxBodyBytes = 1 << 20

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
	if !iamdriver.IsGUID(id) {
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

	info, created, err := h.iam.PutRoleAssignment(r.Context(), &iamdriver.RoleAssignmentConfig{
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
func (h *Handler) findRoleAssignment(ctx context.Context, scope, id string) (*iamdriver.RoleAssignmentInfo, bool) {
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
func buildRoleAssignmentEnvelope(info *iamdriver.RoleAssignmentInfo) roleAssignmentEnvelope {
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

func (f roleAssignmentFilter) matches(at string, info *iamdriver.RoleAssignmentInfo) bool {
	if f.principalID != "" && !strings.EqualFold(info.PrincipalID, f.principalID) {
		return false
	}

	stored := normalizeScope(info.Scope)

	if f.atScope {
		return scope.IDAtOrBelow(at, stored)
	}

	return scope.IDAtOrBelow(at, stored) || scope.IDAtOrBelow(stored, at)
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

// writeCErr maps canonical cloudemu errors to ARM JSON error responses. The
// reason of an error that has one is its ARM error code.
func writeCErr(w http.ResponseWriter, err error) {
	reason, msg := cerrors.ReasonOf(err), cerrors.Message(err)

	switch {
	case cerrors.IsNotFound(err):
		writeARMError(w, http.StatusNotFound, cmp.Or(reason, "ResourceNotFound"), msg)
	case cerrors.IsAlreadyExists(err):
		writeARMError(w, http.StatusConflict, cmp.Or(reason, "ResourceAlreadyExists"), msg)
	case cerrors.IsInvalidArgument(err):
		writeARMError(w, http.StatusBadRequest, cmp.Or(reason, "InvalidArgument"), msg)
	case cerrors.IsFailedPrecondition(err):
		writeARMError(w, http.StatusConflict, cmp.Or(reason, "Conflict"), msg)
	default:
		azurearm.WriteCErr(w, err)
	}
}
