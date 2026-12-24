package clouddns

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	dnsdriver "github.com/stackshy/cloudemu/v2/services/dns/driver"
)

const (
	kindPolicy                = "dns#policy"
	kindPoliciesList          = "dns#policiesListResponse"
	kindPoliciesPatch         = "dns#policiesPatchResponse"
	kindPoliciesUpdate        = "dns#policiesUpdateResponse"
	kindPolicyNetwork         = "dns#policyNetwork"
	kindPolicyAltNameServer   = "dns#policyAlternativeNameServerConfig"
	kindPolicyAltTargetServer = "dns#policyAlternativeNameServerConfigTargetNameServer"
)

type policyNetworkJSON struct {
	Kind       string `json:"kind,omitempty"`
	NetworkURL string `json:"networkUrl"`
}

type altTargetJSON struct {
	Kind           string `json:"kind,omitempty"`
	IPv4Address    string `json:"ipv4Address,omitempty"`
	ForwardingPath string `json:"forwardingPath,omitempty"`
}

type altNameServerJSON struct {
	Kind              string          `json:"kind,omitempty"`
	TargetNameServers []altTargetJSON `json:"targetNameServers,omitempty"`
	OutboundEndpoints []string        `json:"outboundEndpoints,omitempty"`
}

// policyJSON is the Cloud DNS Policy resource. Booleans are pointers so a patch
// can tell "false" from "absent"; responses set them only when true, as real
// Cloud DNS omits false values.
type policyJSON struct {
	Kind                        string              `json:"kind,omitempty"`
	ID                          zoneID              `json:"id,omitempty"`
	Name                        string              `json:"name,omitempty"`
	Description                 *string             `json:"description,omitempty"`
	EnableInboundForwarding     *bool               `json:"enableInboundForwarding,omitempty"`
	EnableLogging               *bool               `json:"enableLogging,omitempty"`
	Networks                    []policyNetworkJSON `json:"networks,omitempty"`
	AlternativeNameServerConfig *altNameServerJSON  `json:"alternativeNameServerConfig,omitempty"`
}

type policiesListResponse struct {
	Kind          string       `json:"kind"`
	Policies      []policyJSON `json:"policies"`
	NextPageToken string       `json:"nextPageToken,omitempty"`
}

type policyResponse struct {
	Kind   string     `json:"kind"`
	Policy policyJSON `json:"policy"`
}

func truePtr(b bool) *bool {
	if !b {
		return nil
	}

	return &b
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}

	return &s
}

func policyToJSON(p *dnsdriver.GCPPolicy) policyJSON {
	out := policyJSON{
		Kind: kindPolicy, ID: zoneID(p.ID), Name: p.Name, Description: strPtr(p.Description),
		EnableInboundForwarding: truePtr(p.EnableInboundForwarding), EnableLogging: truePtr(p.EnableLogging),
	}

	for _, n := range p.Networks {
		out.Networks = append(out.Networks, policyNetworkJSON{Kind: kindPolicyNetwork, NetworkURL: n})
	}

	if a := p.AlternativeNameServers; a != nil {
		alt := &altNameServerJSON{Kind: kindPolicyAltNameServer, OutboundEndpoints: a.OutboundEndpoints}
		for _, t := range a.TargetNameServers {
			alt.TargetNameServers = append(alt.TargetNameServers,
				altTargetJSON{Kind: kindPolicyAltTargetServer, IPv4Address: t.IPv4Address, ForwardingPath: t.ForwardingPath})
		}

		out.AlternativeNameServerConfig = alt
	}

	return out
}

func policyFromJSON(j *policyJSON) dnsdriver.GCPPolicy {
	p := dnsdriver.GCPPolicy{Name: j.Name, Networks: []string{}}
	if j.Description != nil {
		p.Description = *j.Description
	}

	p.EnableInboundForwarding = j.EnableInboundForwarding != nil && *j.EnableInboundForwarding
	p.EnableLogging = j.EnableLogging != nil && *j.EnableLogging

	for _, n := range j.Networks {
		p.Networks = append(p.Networks, n.NetworkURL)
	}

	if a := j.AlternativeNameServerConfig; a != nil {
		alt := &dnsdriver.AlternativeNameServerConfig{OutboundEndpoints: a.OutboundEndpoints}
		for _, t := range a.TargetNameServers {
			alt.TargetNameServers = append(alt.TargetNameServers,
				dnsdriver.ForwardingTarget{IPv4Address: t.IPv4Address, ForwardingPath: t.ForwardingPath})
		}

		p.AlternativeNameServers = alt
	}

	return p
}

// mergePolicyPatch overlays the fields a patch request carries onto cur.
func mergePolicyPatch(cur *dnsdriver.GCPPolicy, req *policyJSON, raw map[string]any) dnsdriver.GCPPolicy {
	in := policyFromJSON(req)
	out := *cur

	if _, ok := raw["description"]; ok {
		out.Description = in.Description
	}

	if _, ok := raw["enableInboundForwarding"]; ok {
		out.EnableInboundForwarding = in.EnableInboundForwarding
	}

	if _, ok := raw["enableLogging"]; ok {
		out.EnableLogging = in.EnableLogging
	}

	if _, ok := raw["networks"]; ok {
		out.Networks = in.Networks
	}

	if _, ok := raw["alternativeNameServerConfig"]; ok {
		out.AlternativeNameServers = in.AlternativeNameServers
	}

	return out
}

//nolint:dupl // policies and response policies are parallel resource kinds with the same shape
func (h *Handler) servePolicies(w http.ResponseWriter, r *http.Request, rt *route) {
	x, ok := h.extras(w)
	if !ok {
		return
	}

	ops := crudOps{
		create: func(w http.ResponseWriter, r *http.Request) { createPolicy(w, r, rt, x) },
		list:   func(w http.ResponseWriter, r *http.Request) { listPolicies(w, r, rt, x) },
		get: func(w http.ResponseWriter, r *http.Request) {
			p, err := x.GetPolicy(r.Context(), rt.project, rt.item)
			writePolicy(w, p, err)
		},
		remove: func(w http.ResponseWriter, r *http.Request) {
			writeNoContent(w, x.DeletePolicy(r.Context(), rt.project, rt.item))
		},
		change: func(w http.ResponseWriter, r *http.Request) { changePolicy(w, r, rt, x) },
	}
	ops.serve(w, r, rt.item != "")
}

// writeNoContent answers a delete: 204 on success, the mapped error otherwise.
func writeNoContent(w http.ResponseWriter, err error) {
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func writePolicy(w http.ResponseWriter, p *dnsdriver.GCPPolicy, err error) {
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, policyToJSON(p))
}

func createPolicy(w http.ResponseWriter, r *http.Request, rt *route, x dnsdriver.GCPExtras) {
	var req policyJSON
	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	in := policyFromJSON(&req)
	p, err := x.CreatePolicy(r.Context(), rt.project, &in)
	writePolicy(w, p, err)
}

func listPolicies(w http.ResponseWriter, r *http.Request, rt *route, x dnsdriver.GCPExtras) {
	all, err := x.ListPolicies(r.Context(), rt.project)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	writePage(w, r, all, policyToJSON, func(out []policyJSON, next string) {
		gcprest.WriteJSON(w, http.StatusOK, policiesListResponse{Kind: kindPoliciesList, Policies: out, NextPageToken: next})
	})
}

// changePolicy serves policies.patch (merge) and policies.update (replace).
//
//nolint:dupl // policies and response policies are parallel resource kinds with the same shape
func changePolicy(w http.ResponseWriter, r *http.Request, rt *route, x dnsdriver.GCPExtras) {
	var req policyJSON

	raw, ok := decodeWithPresence(w, r, &req)
	if !ok {
		return
	}

	patch := r.Method == http.MethodPatch
	next := policyFromJSON(&req)
	next.Name = rt.item

	if patch {
		cur, err := x.GetPolicy(r.Context(), rt.project, rt.item)
		if err != nil {
			gcprest.WriteCErr(w, err)
			return
		}

		next = mergePolicyPatch(cur, &req, raw)
	}

	p, err := x.UpdatePolicy(r.Context(), rt.project, &next)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	kind := kindPoliciesUpdate
	if patch {
		kind = kindPoliciesPatch
	}

	gcprest.WriteJSON(w, http.StatusOK, policyResponse{Kind: kind, Policy: policyToJSON(p)})
}
