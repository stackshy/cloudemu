package iam

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// serveRoleDefinitions dispatches PUT/GET/DELETE by verb. id is "" for a
// collection (list) request.
func (h *Handler) serveRoleDefinitions(w http.ResponseWriter, r *http.Request, scope, id string) {
	switch r.Method {
	case http.MethodPut:
		if id == "" {
			writeCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "PUT requires a role definition id"))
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
			writeCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "DELETE requires a role definition id"))
			return
		}

		h.deleteRoleDefinition(w, r, id)
	default:
		writeCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "unsupported verb on roleDefinitions: "+r.Method))
	}
}

// createOrUpdateRoleDefinition answers 201 for a create and for an update:
// armauthorization models no other success status for this operation, unlike
// most ARM resources, which answer 200 on update.
func (h *Handler) createOrUpdateRoleDefinition(w http.ResponseWriter, r *http.Request, scope, id string) {
	var in createOrUpdateRoleDefinitionInput
	if !decodeJSONBody(w, r, &in) {
		return
	}

	cfg := iamdriver.AzureRoleDefinitionConfig{
		ID:               id,
		Scope:            scope,
		RoleName:         in.Properties.RoleName,
		Description:      in.Properties.Description,
		Type:             in.Properties.Type,
		AssignableScopes: in.Properties.AssignableScopes,
	}

	for _, p := range in.Properties.Permissions {
		cfg.Permissions = append(cfg.Permissions, iamdriver.AzureRolePermission(p))
	}

	def, err := h.iam.UpsertRoleDefinition(r.Context(), &cfg)
	if err != nil {
		writeCErr(w, err)
		return
	}

	writeARMJSON(w, http.StatusCreated, buildRoleDefinitionEnvelope(def))
}

func (h *Handler) getRoleDefinition(w http.ResponseWriter, r *http.Request, scope, id string) {
	def, err := h.iam.GetRoleDefinition(r.Context(), scope, id)
	if err != nil {
		writeCErr(w, err)
		return
	}

	writeARMJSON(w, http.StatusOK, buildRoleDefinitionEnvelope(def))
}

func (h *Handler) listRoleDefinitions(w http.ResponseWriter, r *http.Request, scope string) {
	defs, err := h.iam.ListRoleDefinitions(r.Context(), scope, parseRoleDefinitionFilter(r.URL.Query().Get("$filter")))
	if err != nil {
		writeCErr(w, err)
		return
	}

	out := roleDefinitionList{Value: make([]roleDefinitionEnvelope, 0, len(defs))}
	for i := range defs {
		out.Value = append(out.Value, buildRoleDefinitionEnvelope(&defs[i]))
	}

	writeARMJSON(w, http.StatusOK, out)
}

// deleteRoleDefinition deletes the role and echoes back the prior resource
// (the SDK's RoleDefinitionsClientDeleteResponse carries a RoleDefinition
// body). Azure answers 204 for a definition that is already gone.
func (h *Handler) deleteRoleDefinition(w http.ResponseWriter, r *http.Request, id string) {
	def, err := h.iam.DeleteRoleDefinition(r.Context(), id)

	switch {
	case cerrors.IsNotFound(err):
		w.WriteHeader(http.StatusNoContent)
	case err != nil:
		writeCErr(w, err)
	default:
		writeARMJSON(w, http.StatusOK, buildRoleDefinitionEnvelope(def))
	}
}

// parseRoleDefinitionFilter reads the subset of a roleDefinitions $filter that
// cloudemu supports: roleName eq '{name}' (what azurerm sends to resolve
// role_definition_name) and type eq 'BuiltInRole'|'CustomRole', combinable
// with "and".
func parseRoleDefinitionFilter(raw string) iamdriver.AzureRoleDefinitionFilter {
	var filter iamdriver.AzureRoleDefinitionFilter

	for _, clause := range splitODataAnd(raw) {
		clause = strings.TrimSpace(clause)
		lower := strings.ToLower(clause)

		switch {
		case strings.HasPrefix(lower, "rolename eq "):
			filter.RoleName = trimODataString(clause[len("roleName eq "):])
		case strings.HasPrefix(lower, "type eq "):
			filter.Type = trimODataString(clause[len("type eq "):])
		}
	}

	return filter
}

// buildRoleDefinitionEnvelope returns the ARM JSON envelope for a single role
// definition.
func buildRoleDefinitionEnvelope(def *iamdriver.AzureRoleDefinition) roleDefinitionEnvelope {
	props := roleDefinitionProperties{
		RoleName:         def.RoleName,
		Description:      def.Description,
		Type:             def.Type,
		AssignableScopes: def.AssignableScopes,
		CreatedOn:        def.CreatedOn,
		UpdatedOn:        def.UpdatedOn,
	}

	for _, p := range def.Permissions {
		props.Permissions = append(props.Permissions, permission(p))
	}

	return roleDefinitionEnvelope{
		// The tenant root scope "/" yields "/providers/...", not "//providers/...".
		ID:         strings.TrimSuffix(def.Scope, "/") + providerSegmentCanonical + roleDefinitionsCanonical + "/" + def.ID,
		Name:       def.ID,
		Type:       typeRoleDefinition,
		Properties: props,
	}
}
