package cosmosaccount

// Cosmos SQL data-plane RBAC control plane:
// .../databaseAccounts/{a}/sqlRoleDefinitions[/{id}] and
// .../databaseAccounts/{a}/sqlRoleAssignments[/{id}]. Create, update and
// delete are long-running in real Azure; the emulator completes them inline
// (200 with the body, or 204 for delete) so the SDK pollers finish on the
// first response.

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
)

const (
	subRoleDefinitions = "sqlroledefinitions"
	subRoleAssignments = "sqlroleassignments"

	typeRoleDefinition = providerName + "/" + resourceType + "/sqlRoleDefinitions"
	typeRoleAssignment = providerName + "/" + resourceType + "/sqlRoleAssignments"

	actionReadOnlyKeys = "readonlykeys"

	// rbacItemDepth is {account}/{collection}/{id}.
	rbacItemDepth = 3
)

type armRoleDefinition struct {
	ID         string                  `json:"id,omitempty"`
	Name       string                  `json:"name,omitempty"`
	Type       string                  `json:"type,omitempty"`
	Properties *armRoleDefinitionProps `json:"properties,omitempty"`
}

type armRoleDefinitionProps struct {
	RoleName         string                          `json:"roleName,omitempty"`
	Type             string                          `json:"type,omitempty"`
	AssignableScopes []string                        `json:"assignableScopes,omitempty"`
	Permissions      []dbdriver.CosmosRolePermission `json:"permissions,omitempty"`
}

type armRoleAssignment struct {
	ID         string                  `json:"id,omitempty"`
	Name       string                  `json:"name,omitempty"`
	Type       string                  `json:"type,omitempty"`
	Properties *armRoleAssignmentProps `json:"properties,omitempty"`
}

type armRoleAssignmentProps struct {
	RoleDefinitionID string `json:"roleDefinitionId,omitempty"`
	Scope            string `json:"scope,omitempty"`
	PrincipalID      string `json:"principalId,omitempty"`
}

func isRBACSubResource(sub string) bool {
	s := strings.ToLower(sub)

	return s == subRoleDefinitions || s == subRoleAssignments
}

// serveRBAC routes a role definition or role assignment request.
func (h *Handler) serveRBAC(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if rp.Depth > rbacItemDepth || rp.SubResourceAction != "" {
		azurearm.WriteError(w, http.StatusNotFound, "NotFound", "unsupported path")
		return
	}

	if !h.accountInScope(w, r, rp) {
		return
	}

	accountID := azurearm.BuildResourceID(rp.Subscription, rp.ResourceGroup, providerName, resourceType, rp.ResourceName)

	if strings.EqualFold(rp.SubResource, subRoleDefinitions) {
		h.serveRoleDefinitions(w, r, rp, accountID)
		return
	}

	h.serveRoleAssignments(w, r, rp, accountID)
}

func (h *Handler) serveRoleDefinitions(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, accountID string) {
	account, id := rp.ResourceName, rp.SubResourceName

	switch {
	case id == "" && r.Method == http.MethodGet:
		defs := h.db.Meta().ListRoleDefinitions(account, accountID)
		out := make([]armRoleDefinition, 0, len(defs))

		for i := range defs {
			out = append(out, renderRoleDefinition(accountID, &defs[i]))
		}

		writeRBACList(w, out)
	case id == "":
		writeMethodNotAllowed(w)
	case r.Method == http.MethodPut:
		h.putRoleDefinition(w, r, account, accountID, id)
	case r.Method == http.MethodGet:
		def, err := h.db.Meta().GetRoleDefinition(account, accountID, id)
		if err != nil {
			writeRBACErr(w, err)
			return
		}

		azurearm.WriteJSON(w, http.StatusOK, renderRoleDefinition(accountID, &def))
	case r.Method == http.MethodDelete:
		writeRBACDelete(w, h.db.Meta().DeleteRoleDefinition(account, accountID, id))
	default:
		writeMethodNotAllowed(w)
	}
}

func (h *Handler) putRoleDefinition(w http.ResponseWriter, r *http.Request, account, accountID, id string) {
	var body armRoleDefinition
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	def := dbdriver.CosmosRoleDefinition{ID: id}
	if p := body.Properties; p != nil {
		def.RoleName, def.Type, def.AssignableScopes, def.Permissions = p.RoleName, p.Type, p.AssignableScopes, p.Permissions
	}

	stored, _, err := h.db.Meta().PutRoleDefinition(account, accountID, &def)
	if err != nil {
		writeRBACErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, renderRoleDefinition(accountID, &stored))
}

func (h *Handler) serveRoleAssignments(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, accountID string) {
	account, id := rp.ResourceName, rp.SubResourceName

	switch {
	case id == "" && r.Method == http.MethodGet:
		list := h.db.Meta().ListRoleAssignments(account)
		out := make([]armRoleAssignment, 0, len(list))

		for i := range list {
			out = append(out, renderRoleAssignment(accountID, &list[i]))
		}

		writeRBACList(w, out)
	case id == "":
		writeMethodNotAllowed(w)
	case r.Method == http.MethodPut:
		h.putRoleAssignment(w, r, account, accountID, id)
	case r.Method == http.MethodGet:
		ra, err := h.db.Meta().GetRoleAssignment(account, id)
		if err != nil {
			writeRBACErr(w, err)
			return
		}

		azurearm.WriteJSON(w, http.StatusOK, renderRoleAssignment(accountID, &ra))
	case r.Method == http.MethodDelete:
		writeRBACDelete(w, h.db.Meta().DeleteRoleAssignment(account, id))
	default:
		writeMethodNotAllowed(w)
	}
}

func (h *Handler) putRoleAssignment(w http.ResponseWriter, r *http.Request, account, accountID, id string) {
	var body armRoleAssignment
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	ra := dbdriver.CosmosRoleAssignment{ID: id}
	if p := body.Properties; p != nil {
		ra.RoleDefinitionID, ra.Scope, ra.PrincipalID = p.RoleDefinitionID, p.Scope, p.PrincipalID
	}

	stored, _, err := h.db.Meta().PutRoleAssignment(account, accountID, &ra)
	if err != nil {
		writeRBACErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, renderRoleAssignment(accountID, &stored))
}

// writeRBACList writes an ARM list envelope.
func writeRBACList[T any](w http.ResponseWriter, items []T) {
	azurearm.WriteJSON(w, http.StatusOK, struct {
		Value []T `json:"value"`
	}{Value: items})
}

func writeMethodNotAllowed(w http.ResponseWriter) {
	azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
}

func renderRoleDefinition(accountID string, d *dbdriver.CosmosRoleDefinition) armRoleDefinition {
	return armRoleDefinition{
		ID:   accountID + "/sqlRoleDefinitions/" + d.ID,
		Name: d.ID,
		Type: typeRoleDefinition,
		Properties: &armRoleDefinitionProps{
			RoleName: d.RoleName, Type: d.Type, AssignableScopes: d.AssignableScopes, Permissions: d.Permissions,
		},
	}
}

func renderRoleAssignment(accountID string, ra *dbdriver.CosmosRoleAssignment) armRoleAssignment {
	return armRoleAssignment{
		ID:   accountID + "/sqlRoleAssignments/" + ra.ID,
		Name: ra.ID,
		Type: typeRoleAssignment,
		Properties: &armRoleAssignmentProps{
			RoleDefinitionID: ra.RoleDefinitionID, Scope: ra.Scope, PrincipalID: ra.PrincipalID,
		},
	}
}

// writeRBACDelete answers a delete: 204 when the record is gone (an absent one
// included, so the SDK delete poller finishes), the error otherwise.
func writeRBACDelete(w http.ResponseWriter, err error) {
	if err != nil && !cerrors.IsNotFound(err) {
		writeRBACErr(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// writeRBACErr maps provider errors to the Cosmos resource provider's codes.
func writeRBACErr(w http.ResponseWriter, err error) {
	switch {
	case cerrors.IsNotFound(err):
		azurearm.WriteError(w, http.StatusNotFound, "NotFound", cerrors.Message(err))
	case cerrors.IsInvalidArgument(err):
		azurearm.WriteError(w, http.StatusBadRequest, "BadRequest", cerrors.Message(err))
	default:
		azurearm.WriteCErr(w, err)
	}
}
