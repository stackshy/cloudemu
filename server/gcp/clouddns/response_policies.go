package clouddns

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	dnsdriver "github.com/stackshy/cloudemu/v2/services/dns/driver"
)

const (
	kindResponsePolicy        = "dns#responsePolicy"
	kindResponsePoliciesList  = "dns#responsePoliciesListResponse"
	kindResponsePoliciesPatch = "dns#responsePoliciesPatchResponse"
	kindResponsePoliciesUpd   = "dns#responsePoliciesUpdateResponse"
	kindResponsePolicyNetwork = "dns#responsePolicyNetwork"
	kindResponsePolicyGKE     = "dns#responsePolicyGKECluster"
	kindResponsePolicyRule    = "dns#responsePolicyRule"
	kindRulesList             = "dns#responsePolicyRulesListResponse"
	kindRulesPatch            = "dns#responsePolicyRulesPatchResponse"
	kindRulesUpdate           = "dns#responsePolicyRulesUpdateResponse"
	kindRuleLocalData         = "dns#responsePolicyRuleLocalData"
)

type gkeClusterJSON struct {
	Kind           string `json:"kind,omitempty"`
	GKEClusterName string `json:"gkeClusterName"`
}

type responsePolicyJSON struct {
	Kind               string              `json:"kind,omitempty"`
	ID                 zoneID              `json:"id,omitempty"`
	ResponsePolicyName string              `json:"responsePolicyName,omitempty"`
	Description        *string             `json:"description,omitempty"`
	Networks           []policyNetworkJSON `json:"networks,omitempty"`
	GKEClusters        []gkeClusterJSON    `json:"gkeClusters,omitempty"`
	Labels             map[string]string   `json:"labels,omitempty"`
}

type responsePoliciesListResponse struct {
	Kind             string               `json:"kind"`
	ResponsePolicies []responsePolicyJSON `json:"responsePolicies"`
	NextPageToken    string               `json:"nextPageToken,omitempty"`
}

type responsePolicyResponse struct {
	Kind           string             `json:"kind"`
	ResponsePolicy responsePolicyJSON `json:"responsePolicy"`
}

type ruleLocalDataJSON struct {
	Kind       string                  `json:"kind,omitempty"`
	LocalDatas []resourceRecordSetJSON `json:"localDatas,omitempty"`
}

type ruleJSON struct {
	Kind      string             `json:"kind,omitempty"`
	RuleName  string             `json:"ruleName,omitempty"`
	DNSName   string             `json:"dnsName,omitempty"`
	LocalData *ruleLocalDataJSON `json:"localData,omitempty"`
	Behavior  string             `json:"behavior,omitempty"`
}

type rulesListResponse struct {
	Kind          string     `json:"kind"`
	Rules         []ruleJSON `json:"responsePolicyRules"`
	NextPageToken string     `json:"nextPageToken,omitempty"`
}

type ruleResponse struct {
	Kind string   `json:"kind"`
	Rule ruleJSON `json:"responsePolicyRule"`
}

func responsePolicyToJSON(p *dnsdriver.GCPResponsePolicy) responsePolicyJSON {
	out := responsePolicyJSON{
		Kind: kindResponsePolicy, ID: zoneID(p.ID), ResponsePolicyName: p.Name,
		Description: strPtr(p.Description), Labels: p.Labels,
	}

	for _, n := range p.Networks {
		out.Networks = append(out.Networks, policyNetworkJSON{Kind: kindResponsePolicyNetwork, NetworkURL: n})
	}

	for _, g := range p.GKEClusters {
		out.GKEClusters = append(out.GKEClusters, gkeClusterJSON{Kind: kindResponsePolicyGKE, GKEClusterName: g})
	}

	return out
}

func responsePolicyFromJSON(j *responsePolicyJSON) dnsdriver.GCPResponsePolicy {
	p := dnsdriver.GCPResponsePolicy{Name: j.ResponsePolicyName, Labels: j.Labels, Networks: []string{}, GKEClusters: []string{}}
	if j.Description != nil {
		p.Description = *j.Description
	}

	for _, n := range j.Networks {
		p.Networks = append(p.Networks, n.NetworkURL)
	}

	for _, g := range j.GKEClusters {
		p.GKEClusters = append(p.GKEClusters, g.GKEClusterName)
	}

	return p
}

//nolint:dupl // policies and response policies are parallel resource kinds with the same shape
func (h *Handler) serveResponsePolicies(w http.ResponseWriter, r *http.Request, rt *route) {
	x, ok := h.extras(w)
	if !ok {
		return
	}

	if rt.rules {
		serveRules(w, r, rt, x)
		return
	}

	ops := crudOps{
		create: func(w http.ResponseWriter, r *http.Request) { createResponsePolicy(w, r, rt, x) },
		list:   func(w http.ResponseWriter, r *http.Request) { listResponsePolicies(w, r, rt, x) },
		get: func(w http.ResponseWriter, r *http.Request) {
			p, err := x.GetResponsePolicy(r.Context(), rt.project, rt.item)
			writeResponsePolicy(w, p, err)
		},
		remove: func(w http.ResponseWriter, r *http.Request) {
			writeNoContent(w, x.DeleteResponsePolicy(r.Context(), rt.project, rt.item))
		},
		change: func(w http.ResponseWriter, r *http.Request) { changeResponsePolicy(w, r, rt, x) },
	}
	ops.serve(w, r, rt.item != "")
}

func createResponsePolicy(w http.ResponseWriter, r *http.Request, rt *route, x dnsdriver.GCPExtras) {
	var req responsePolicyJSON
	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	in := responsePolicyFromJSON(&req)
	p, err := x.CreateResponsePolicy(r.Context(), rt.project, &in)
	writeResponsePolicy(w, p, err)
}

func writeResponsePolicy(w http.ResponseWriter, p *dnsdriver.GCPResponsePolicy, err error) {
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, responsePolicyToJSON(p))
}

func listResponsePolicies(w http.ResponseWriter, r *http.Request, rt *route, x dnsdriver.GCPExtras) {
	all, err := x.ListResponsePolicies(r.Context(), rt.project)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	writePage(w, r, all, responsePolicyToJSON,
		func(out []responsePolicyJSON, next string) {
			gcprest.WriteJSON(w, http.StatusOK,
				responsePoliciesListResponse{Kind: kindResponsePoliciesList, ResponsePolicies: out, NextPageToken: next})
		})
}

//nolint:dupl // policies and response policies are parallel resource kinds with the same shape
func changeResponsePolicy(w http.ResponseWriter, r *http.Request, rt *route, x dnsdriver.GCPExtras) {
	var req responsePolicyJSON

	raw, ok := decodeWithPresence(w, r, &req)
	if !ok {
		return
	}

	patch := r.Method == http.MethodPatch
	next := responsePolicyFromJSON(&req)
	next.Name = rt.item

	if patch {
		cur, err := x.GetResponsePolicy(r.Context(), rt.project, rt.item)
		if err != nil {
			gcprest.WriteCErr(w, err)
			return
		}

		next = mergeResponsePolicyPatch(cur, &next, raw)
	}

	p, err := x.UpdateResponsePolicy(r.Context(), rt.project, &next)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	kind := kindResponsePoliciesUpd
	if patch {
		kind = kindResponsePoliciesPatch
	}

	gcprest.WriteJSON(w, http.StatusOK, responsePolicyResponse{Kind: kind, ResponsePolicy: responsePolicyToJSON(p)})
}

func mergeResponsePolicyPatch(cur, in *dnsdriver.GCPResponsePolicy, raw map[string]any) dnsdriver.GCPResponsePolicy {
	out := *cur

	if _, ok := raw["description"]; ok {
		out.Description = in.Description
	}

	if _, ok := raw["networks"]; ok {
		out.Networks = in.Networks
	}

	if _, ok := raw["gkeClusters"]; ok {
		out.GKEClusters = in.GKEClusters
	}

	if _, ok := raw["labels"]; ok {
		out.Labels = in.Labels
	}

	return out
}

func ruleToJSON(r *dnsdriver.GCPResponsePolicyRule) ruleJSON {
	out := ruleJSON{Kind: kindResponsePolicyRule, RuleName: r.RuleName, DNSName: r.DNSName, Behavior: r.Behavior}

	if len(r.LocalData) > 0 {
		ld := &ruleLocalDataJSON{Kind: kindRuleLocalData}
		for _, rs := range r.LocalData {
			ld.LocalDatas = append(ld.LocalDatas, resourceRecordSetJSON{
				Kind: kindResourceRecordSet, Name: rs.Name, Type: rs.Type, TTL: int64(rs.TTL), Rrdatas: rs.Rrdatas,
			})
		}

		out.LocalData = ld
	}

	return out
}

func ruleFromJSON(j *ruleJSON) dnsdriver.GCPResponsePolicyRule {
	r := dnsdriver.GCPResponsePolicyRule{RuleName: j.RuleName, DNSName: j.DNSName, Behavior: j.Behavior}

	if j.LocalData != nil {
		for _, rs := range j.LocalData.LocalDatas {
			r.LocalData = append(r.LocalData, dnsdriver.RuleRecordSet{Name: rs.Name, Type: rs.Type, TTL: int(rs.TTL), Rrdatas: rs.Rrdatas})
		}
	}

	return r
}

func serveRules(w http.ResponseWriter, r *http.Request, rt *route, x dnsdriver.GCPExtras) {
	ops := crudOps{
		create: func(w http.ResponseWriter, r *http.Request) { createRule(w, r, rt, x) },
		list:   func(w http.ResponseWriter, r *http.Request) { listRules(w, r, rt, x) },
		get: func(w http.ResponseWriter, r *http.Request) {
			rule, err := x.GetResponsePolicyRule(r.Context(), rt.project, rt.item, rt.ruleName)
			writeRule(w, rule, err)
		},
		remove: func(w http.ResponseWriter, r *http.Request) {
			writeNoContent(w, x.DeleteResponsePolicyRule(r.Context(), rt.project, rt.item, rt.ruleName))
		},
		change: func(w http.ResponseWriter, r *http.Request) { changeRule(w, r, rt, x) },
	}
	ops.serve(w, r, rt.ruleName != "")
}

func createRule(w http.ResponseWriter, r *http.Request, rt *route, x dnsdriver.GCPExtras) {
	var req ruleJSON
	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	in := ruleFromJSON(&req)
	rule, err := x.CreateResponsePolicyRule(r.Context(), rt.project, rt.item, &in)
	writeRule(w, rule, err)
}

func writeRule(w http.ResponseWriter, rule *dnsdriver.GCPResponsePolicyRule, err error) {
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, ruleToJSON(rule))
}

func listRules(w http.ResponseWriter, r *http.Request, rt *route, x dnsdriver.GCPExtras) {
	all, err := x.ListResponsePolicyRules(r.Context(), rt.project, rt.item)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	writePage(w, r, all, ruleToJSON, func(out []ruleJSON, next string) {
		gcprest.WriteJSON(w, http.StatusOK, rulesListResponse{Kind: kindRulesList, Rules: out, NextPageToken: next})
	})
}

func changeRule(w http.ResponseWriter, r *http.Request, rt *route, x dnsdriver.GCPExtras) {
	var req ruleJSON

	raw, ok := decodeWithPresence(w, r, &req)
	if !ok {
		return
	}

	patch := r.Method == http.MethodPatch
	next := ruleFromJSON(&req)
	next.RuleName = rt.ruleName

	if patch {
		cur, err := x.GetResponsePolicyRule(r.Context(), rt.project, rt.item, rt.ruleName)
		if err != nil {
			gcprest.WriteCErr(w, err)
			return
		}

		next = mergeRulePatch(cur, &next, raw)
	}

	rule, err := x.UpdateResponsePolicyRule(r.Context(), rt.project, rt.item, &next)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	kind := kindRulesUpdate
	if patch {
		kind = kindRulesPatch
	}

	gcprest.WriteJSON(w, http.StatusOK, ruleResponse{Kind: kind, Rule: ruleToJSON(rule)})
}

// mergeRulePatch overlays a patch onto a rule. localData and behavior are the
// rule's mutually exclusive action, so setting one clears the other.
func mergeRulePatch(cur, in *dnsdriver.GCPResponsePolicyRule, raw map[string]any) dnsdriver.GCPResponsePolicyRule {
	out := *cur

	if _, ok := raw["dnsName"]; ok {
		out.DNSName = in.DNSName
	}

	_, hasLocal := raw["localData"]
	_, hasBehavior := raw["behavior"]

	if hasLocal {
		out.LocalData, out.Behavior = in.LocalData, ""
	}

	if hasBehavior {
		out.Behavior = in.Behavior
		if in.Behavior != "" {
			out.LocalData = nil
		}
	}

	return out
}
