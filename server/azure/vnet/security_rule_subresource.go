package vnet

import (
	"context"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// routeSecurityRule serves the SecurityRulesClient / azurerm_network_security_rule
// sub-resource surface: PUT/GET/DELETE .../networkSecurityGroups/{nsg}/securityRules/{rule}
// and GET .../networkSecurityGroups/{nsg}/securityRules (list). Registered
// from routeNSG before any whole-NSG handler ever sees the request, so a
// standalone rule op mutates only the addressed rule and preserves siblings.
//
//nolint:gocritic,dupl // rp is request-scoped; mirrors routeVNetPeering over a distinct sub-resource by design
func (h *Handler) routeSecurityRule(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	if azurearm.TooDeep(w, r, &rp, childMaxDepth) {
		return
	}

	if rp.SubResourceName == "" {
		if r.Method != http.MethodGet {
			azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
			return
		}

		h.listSecurityRules(w, r, rp)

		return
	}

	switch r.Method {
	case http.MethodPut:
		h.putSecurityRule(w, r, rp)
	case http.MethodGet:
		h.getSecurityRule(w, r, rp)
	case http.MethodDelete:
		h.deleteSecurityRule(w, r, rp)
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
	}
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) listSecurityRules(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	info, err := findNSGInGroup(r.Context(), h.net, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	nsgID := azurearm.BuildResourceID(rp.Subscription, rp.ResourceGroup, providerName, typeNSG, rp.ResourceName)

	rules := h.customRules(r.Context(), info.ID)

	azurearm.WriteJSON(w, http.StatusOK, securityRuleListResponse{Value: fromAzureNSGRules(nsgID, rules)})
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) getSecurityRule(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	info, err := findNSGInGroup(r.Context(), h.net, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	nsgID := azurearm.BuildResourceID(rp.Subscription, rp.ResourceGroup, providerName, typeNSG, rp.ResourceName)

	for _, rule := range h.customRules(r.Context(), info.ID) {
		if rule.Name == rp.SubResourceName {
			azurearm.WriteJSON(w, http.StatusOK, fromAzureNSGRules(nsgID, []netdriver.AzureNSGRule{rule})[0])
			return
		}
	}

	azurearm.WriteCErr(w, cerrors.New(cerrors.NotFound, "security rule "+rp.SubResourceName+" not found"))
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) putSecurityRule(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	meta, ok := h.azureMeta()
	if !ok {
		azurearm.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "network security groups are not supported by this networking driver"))

		return
	}

	info, err := findNSGInGroup(r.Context(), h.net, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	var body securityRule

	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	// The URL name is authoritative, matching ARM's PUT-by-name semantics.
	body.Name = rp.SubResourceName

	rule := toAzureNSGRules([]securityRule{body})[0]

	updated, err := meta.UpsertAzureNSGRule(r.Context(), info.ID, rule)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	nsgID := azurearm.BuildResourceID(rp.Subscription, rp.ResourceGroup, providerName, typeNSG, rp.ResourceName)

	for _, ru := range updated.SecurityRules {
		if ru.Name == rp.SubResourceName {
			azurearm.WriteJSON(w, http.StatusOK, fromAzureNSGRules(nsgID, []netdriver.AzureNSGRule{ru})[0])
			return
		}
	}

	azurearm.WriteCErr(w, cerrors.New(cerrors.Internal, "security rule not found after create"))
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) deleteSecurityRule(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	meta, ok := h.azureMeta()
	if !ok {
		azurearm.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "network security groups are not supported by this networking driver"))

		return
	}

	info, err := findNSGInGroup(r.Context(), h.net, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	if err := meta.DeleteAzureNSGRule(r.Context(), info.ID, rp.SubResourceName); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	w.WriteHeader(http.StatusOK)
}

// customRules returns the caller-defined security rules stored for the NSG
// with the given driver id (empty when the driver carries no Azure metadata
// or the NSG has none yet).
func (h *Handler) customRules(ctx context.Context, nsgDriverID string) []netdriver.AzureNSGRule {
	meta, ok := h.azureMeta()
	if !ok {
		return nil
	}

	md, found := meta.GetAzureNSGMetadata(ctx, nsgDriverID)
	if !found {
		return nil
	}

	return md.SecurityRules
}
