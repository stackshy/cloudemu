package synapse

import (
	"net/http"
	"path"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/synapse/driver"
)

func (h *Handler) serveFirewallRule(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if azurearm.TooDeep(w, r, rp, childMaxDepth) {
		return
	}

	switch {
	case rp.SubResourceName == "":
		if onlyGet(w, r) {
			list, err := h.synapse.ListFirewallRules(r.Context(), workspaceRef(rp))
			writeList(w, list, err, toFirewallRuleResponse)
		}
	case r.Method == http.MethodPatch:
		methodNotAllowed(w)
	default:
		serveChildItem(w, r, rp, h.putFirewallRule, h.synapse.GetFirewallRule, h.synapse.DeleteFirewallRule, toFirewallRuleResponse)
	}
}

// putFirewallRule creates or replaces a rule. The work is done at once, so the
// armsynapse BeginCreateOrUpdate poller ends on its 201 or 200.
func (h *Handler) putFirewallRule(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var req firewallRuleRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	rule, created, err := h.synapse.CreateOrUpdateFirewallRule(r.Context(), workspaceRef(rp), rp.SubResourceName,
		driver.FirewallRuleRange(req.Properties))

	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}

	writeResource(w, status, rule, err, toFirewallRuleResponse)
}

// replaceAllFirewallRules serves the replaceAllIpFirewallRules action. Its 200
// names the operation it recorded.
func (h *Handler) replaceAllFirewallRules(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if azurearm.TooDeep(w, r, rp, wsActionDepth) {
		return
	}

	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}

	var req replaceAllFirewallRulesRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	rules := make(map[string]driver.FirewallRuleRange, len(req.IPFirewallRules))
	for name, rule := range req.IPFirewallRules {
		rules[name] = driver.FirewallRuleRange(rule)
	}

	if err := h.synapse.ReplaceAllFirewallRules(r.Context(), workspaceRef(rp), rules); err != nil {
		writeErr(w, err)
		return
	}

	var resp replaceAllFirewallRulesResponse
	if op, ok := opdriver.SlotFrom(r.Context()).Operation(); ok {
		resp.OperationID = path.Base(op.Name)
	}

	azurearm.WriteJSON(w, http.StatusOK, resp)
}

func toFirewallRuleResponse(rule *driver.FirewallRule) firewallRuleResponse {
	return firewallRuleResponse{
		ID:   rule.ID,
		Name: rule.Name,
		Type: armTypeFirewallRule,
		Properties: firewallRuleRespProps{
			firewallRuleProps: firewallRuleProps(rule.Range),
			ProvisioningState: rule.ProvisioningState,
		},
	}
}
