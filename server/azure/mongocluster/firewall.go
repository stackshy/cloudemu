package mongocluster

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/mongocluster/driver"
)

const (
	subFirewallRules = "firewallRules"
	firewallArmType  = clusterArmType + "/" + subFirewallRules

	// firewallItemDepth is {cluster}/firewallRules/{name}.
	firewallItemDepth = 3
)

type firewallRuleProps struct {
	ProvisioningState string `json:"provisioningState,omitempty"`
	StartIPAddress    string `json:"startIpAddress"`
	EndIPAddress      string `json:"endIpAddress"`
}

type firewallRuleBody struct {
	ID         string             `json:"id,omitempty"`
	Name       string             `json:"name,omitempty"`
	Type       string             `json:"type,omitempty"`
	Properties *firewallRuleProps `json:"properties,omitempty"`
}

// listFirewallRules serves GET .../firewallRules.
func (h *Handler) listFirewallRules(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodGet {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	rules, err := h.store.ListFirewallRules(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := make([]firewallRuleBody, 0, len(rules))
	for i := range rules {
		out = append(out, toFirewallRuleBody(rp, &rules[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, map[string]any{"value": out})
}

// serveFirewallRules routes .../mongoClusters/{c}/firewallRules[/{name}].
// Create, update and delete are long-running in real Azure; the emulator
// completes them inline (200 or 201 with the body, 204 for delete).
func (h *Handler) serveFirewallRules(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if rp.Depth > firewallItemDepth || rp.SubResourceAction != "" {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonInvalidResourceType, "unknown sub-resource path"))
		return
	}

	if rp.SubResourceName == "" {
		h.listFirewallRules(w, r, rp)
		return
	}

	switch r.Method {
	case http.MethodPut:
		h.putFirewallRule(w, r, rp)
	case http.MethodGet:
		rule, err := h.store.GetFirewallRule(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName, rp.SubResourceName)
		if err != nil {
			azurearm.WriteCErr(w, err)
			return
		}

		azurearm.WriteJSON(w, http.StatusOK, toFirewallRuleBody(rp, &rule))
	case http.MethodDelete:
		if _, err := h.store.DeleteFirewallRule(
			r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName, rp.SubResourceName); err != nil {
			azurearm.WriteCErr(w, err)
			return
		}

		w.WriteHeader(http.StatusNoContent)
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
	}
}

func (h *Handler) putFirewallRule(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var body firewallRuleBody
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	in := driver.FirewallRule{Name: rp.SubResourceName}
	if body.Properties != nil {
		in.StartIPAddress, in.EndIPAddress = body.Properties.StartIPAddress, body.Properties.EndIPAddress
	}

	rule, created, err := h.store.CreateOrUpdateFirewallRule(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName, &in)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}

	azurearm.WriteJSON(w, status, toFirewallRuleBody(rp, &rule))
}

func toFirewallRuleBody(rp *azurearm.ResourcePath, rule *driver.FirewallRule) firewallRuleBody {
	return firewallRuleBody{
		ID: azurearm.BuildResourceID(rp.Subscription, rp.ResourceGroup, providerName, clusterType, rp.ResourceName) +
			"/" + subFirewallRules + "/" + rule.Name,
		Name: rule.Name,
		Type: firewallArmType,
		Properties: &firewallRuleProps{
			ProvisioningState: rule.ProvisioningState,
			StartIPAddress:    rule.StartIPAddress,
			EndIPAddress:      rule.EndIPAddress,
		},
	}
}
