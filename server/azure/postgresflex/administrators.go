package postgresflex

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

type armAdministrator struct {
	ID         string               `json:"id,omitempty"`
	Name       string               `json:"name,omitempty"`
	Type       string               `json:"type,omitempty"`
	Properties *armAdministratorCfg `json:"properties,omitempty"`
}

type armAdministratorCfg struct {
	ObjectID      string `json:"objectId,omitempty"`
	PrincipalName string `json:"principalName,omitempty"`
	PrincipalType string `json:"principalType,omitempty"`
	TenantID      string `json:"tenantId,omitempty"`
}

// serveAdministrator answers flexibleServers/{s}/administrators[/{objectId}].
func (h *Handler) serveAdministrator(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	admins, ok := h.db.(rdsdriver.ServerAdministrators)
	if !ok {
		writeUnsupported(w, subAdministrators)
		return
	}

	if _, ok := h.lookupInScope(w, r, rp); !ok {
		return
	}

	ctx, server, objectID := r.Context(), rp.ResourceName, rp.SubResourceName

	switch {
	case r.Method == http.MethodGet && objectID == "":
		items, err := admins.ListServerAdministrators(ctx, server)
		writeList(w, items, err, func(a *rdsdriver.ServerAdministrator) armAdministrator { return toARMAdministrator(a, rp) })
	case r.Method == http.MethodGet:
		getAdministrator(w, r, rp, admins)
	case r.Method == http.MethodPut && objectID != "":
		putAdministrator(w, r, rp, admins)
	case r.Method == http.MethodDelete && objectID != "":
		writeDeleted(w, r, admins.DeleteServerAdministrator(ctx, server, objectID))
	default:
		writeMethodNotAllowed(w)
	}
}

func getAdministrator(
	w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, admins rdsdriver.ServerAdministrators,
) {
	admin, err := admins.GetServerAdministrator(r.Context(), rp.ResourceName, rp.SubResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toARMAdministrator(admin, rp))
}

func putAdministrator(
	w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, admins rdsdriver.ServerAdministrators,
) {
	var body armAdministrator
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	cfg := rdsdriver.ServerAdministratorConfig{Server: rp.ResourceName, ObjectID: rp.SubResourceName}
	if p := body.Properties; p != nil {
		cfg.PrincipalName, cfg.PrincipalType, cfg.TenantID = p.PrincipalName, p.PrincipalType, p.TenantID
	}

	admin, err := admins.SetServerAdministrator(r.Context(), cfg)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	writeAccepted(w, r, toARMAdministrator(admin, rp))
}

func toARMAdministrator(a *rdsdriver.ServerAdministrator, rp *azurearm.ResourcePath) armAdministrator {
	return armAdministrator{
		ID:   childResourceID(rp, subAdministrators, a.ObjectID),
		Name: a.PrincipalName,
		Type: providerName + "/" + resourceFlexibleServers + "/" + subAdministrators,
		Properties: &armAdministratorCfg{
			ObjectID: a.ObjectID, PrincipalName: a.PrincipalName, PrincipalType: a.PrincipalType, TenantID: a.TenantID,
		},
	}
}
