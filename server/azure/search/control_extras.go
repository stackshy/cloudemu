package search

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	srchdriver "github.com/stackshy/cloudemu/v2/services/azuresearch/driver"
)

const (
	fieldID                = "id"
	fieldName              = "name"
	fieldType              = "type"
	fieldProperties        = "properties"
	fieldValue             = "value"
	fieldProvisioningState = "provisioningState"
	fieldLocation          = "location"
	fieldGroupID           = "groupId"
	fieldStatus            = "status"
)

func privateLinkResourceJSON(plr *srchdriver.PrivateLinkResource) map[string]any {
	return map[string]any{
		fieldID:   plr.ID,
		fieldName: plr.Name,
		fieldType: searchProvider + "/searchServices/" + collPLR,
		fieldProperties: map[string]any{
			fieldGroupID:                        plr.GroupID,
			"requiredMembers":                   plr.RequiredMembers,
			"requiredZoneNames":                 plr.RequiredZoneNames,
			"shareablePrivateLinkResourceTypes": []any{},
		},
	}
}

func (h *ControlHandler) servePrivateLinkResources(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)

		return
	}

	plrs, err := h.svc.ListPrivateLinkResources(r.Context(), rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)

		return
	}

	if rp.SubResourceName != "" {
		for i := range plrs {
			if strings.EqualFold(plrs[i].Name, rp.SubResourceName) {
				azurearm.WriteJSON(w, http.StatusOK, privateLinkResourceJSON(&plrs[i]))

				return
			}
		}

		azurearm.WriteCErr(w, cerrors.Newf(cerrors.NotFound, "private link resource %q not found", rp.SubResourceName))

		return
	}

	out := make([]map[string]any, 0, len(plrs))
	for i := range plrs {
		out = append(out, privateLinkResourceJSON(&plrs[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, map[string]any{fieldValue: out})
}

func nspConfigJSON(cfg *srchdriver.NSPConfiguration) map[string]any {
	props := map[string]any{
		fieldProvisioningState: cfg.ProvisioningState,
		"provisioningIssues":   []any{},
	}

	if cfg.PerimeterID != "" || cfg.PerimeterLocation != "" || cfg.PerimeterGUID != "" {
		props["networkSecurityPerimeter"] = map[string]any{
			fieldID:         cfg.PerimeterID,
			fieldLocation:   cfg.PerimeterLocation,
			"perimeterGuid": cfg.PerimeterGUID,
		}
	}

	if cfg.AssociationName != "" || cfg.AccessMode != "" {
		props["resourceAssociation"] = map[string]any{
			fieldName:    cfg.AssociationName,
			"accessMode": cfg.AccessMode,
		}
	}

	if cfg.ProfileName != "" {
		props["profile"] = map[string]any{fieldName: cfg.ProfileName}
	}

	return map[string]any{
		fieldID:         cfg.ID,
		fieldName:       cfg.Name,
		fieldType:       searchProvider + "/searchServices/" + collNSP,
		fieldProperties: props,
	}
}

func (h *ControlHandler) serveNSPConfigs(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	rg, name := rp.ResourceGroup, rp.ResourceName

	if rp.SubResourceName == "" {
		if r.Method != http.MethodGet {
			writeMethodNotAllowed(w)

			return
		}

		cfgs, err := h.svc.ListNSPConfigurations(r.Context(), rg, name)
		if err != nil {
			azurearm.WriteCErr(w, err)

			return
		}

		out := make([]map[string]any, 0, len(cfgs))
		for i := range cfgs {
			out = append(out, nspConfigJSON(&cfgs[i]))
		}

		azurearm.WriteJSON(w, http.StatusOK, map[string]any{fieldValue: out})

		return
	}

	if rp.SubResourceAction == "" {
		if r.Method != http.MethodGet {
			writeMethodNotAllowed(w)

			return
		}

		cfg, err := h.svc.GetNSPConfiguration(r.Context(), rg, name, rp.SubResourceName)
		writeRes(w, nspConfigJSON, cfg, err)

		return
	}

	if !strings.EqualFold(rp.SubResourceAction, actionReconcile) {
		azurearm.WriteUnknownType(w, r, rp)

		return
	}

	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w)

		return
	}

	if err := h.svc.ReconcileNSPConfiguration(r.Context(), rg, name, rp.SubResourceName); err != nil {
		azurearm.WriteCErr(w, err)

		return
	}

	azurearm.AcceptAsync(w, r)
	w.WriteHeader(http.StatusAccepted)
}

func quotaUsageJSON(u *srchdriver.QuotaUsage) map[string]any {
	return map[string]any{
		fieldID:        u.ID,
		"unit":         u.Unit,
		"currentValue": u.CurrentValue,
		"limit":        u.Limit,
		fieldName: map[string]any{
			fieldValue:       u.Name,
			"localizedValue": u.LocalizedValue,
		},
	}
}

func (h *ControlHandler) serveLocationUsages(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if rp.ResourceGroup != "" || !strings.EqualFold(rp.SubResource, subUsages) {
		azurearm.WriteUnknownType(w, r, rp)

		return
	}

	if azurearm.TooDeep(w, r, rp, childMaxDepth) {
		return
	}

	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)

		return
	}

	if rp.SubResourceName != "" {
		u, err := h.svc.GetUsageBySubscriptionSKU(r.Context(), rp.ResourceName, rp.SubResourceName)
		writeRes(w, quotaUsageJSON, u, err)

		return
	}

	usages, err := h.svc.ListUsagesBySubscription(r.Context(), rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)

		return
	}

	out := make([]map[string]any, 0, len(usages))
	for i := range usages {
		out = append(out, quotaUsageJSON(&usages[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, map[string]any{fieldValue: out})
}

func (h *ControlHandler) serveCheckNameAvailability(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if rp.ResourceGroup != "" || rp.Depth > 0 {
		azurearm.WriteUnknownType(w, r, rp)

		return
	}

	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w)

		return
	}

	var body struct {
		Name string `json:"name"`
		Type string `json:"type"`
	}

	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	res, err := h.svc.CheckNameAvailability(r.Context(), body.Name, body.Type)
	if err != nil {
		azurearm.WriteCErr(w, err)

		return
	}

	out := map[string]any{"nameAvailable": res.Available}
	if res.Reason != "" {
		out["reason"] = res.Reason
	}

	if res.Message != "" {
		out["message"] = res.Message
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}
