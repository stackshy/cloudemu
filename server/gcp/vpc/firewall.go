package vpc

import (
	"maps"
	"net/http"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcplist"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) insertFirewall(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if rp.Scope != gcprest.ScopeGlobal {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "firewalls are global"))
		return
	}

	var req firewallRequest

	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	_, err := h.firewalls.InsertGCPFirewall(r.Context(), firewallConfig(&req))
	finishFirewallWrite(w, r, err)
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) getFirewall(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	f, err := h.firewalls.GetGCPFirewall(r.Context(), rp.ResourceName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toFirewallResponse(f, rp.Project, hostOf(r)))
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) listFirewalls(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	rules, err := h.firewalls.ListGCPFirewalls(r.Context())
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	host := hostOf(r)
	items := make([]firewallResponse, 0, len(rules))

	for i := range rules {
		items = append(items, toFirewallResponse(&rules[i], rp.Project, host))
	}

	page, next, ok := gcplist.FilterPage(w, r, items, func(f firewallResponse) string { return f.Name })
	if !ok {
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, firewallListResponse{
		Kind:          "compute#firewallList",
		ID:            "projects/" + rp.Project + "/global/firewalls",
		Items:         page,
		NextPageToken: next,
		SelfLink:      gcprest.SelfLink(host, rp.Project, gcprest.ScopeGlobal, "", "firewalls", ""),
	})
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) deleteFirewall(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	finishFirewallWrite(w, r, h.firewalls.DeleteGCPFirewall(r.Context(), rp.ResourceName))
}

// patchFirewall changes the fields the body carries.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) patchFirewall(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	var req firewallRequest

	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	_, err := h.firewalls.PatchGCPFirewall(r.Context(), rp.ResourceName, firewallConfig(&req))
	finishFirewallWrite(w, r, err)
}

// updateFirewall replaces the rule with the body.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) updateFirewall(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	var req firewallRequest

	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	_, err := h.firewalls.UpdateGCPFirewall(r.Context(), rp.ResourceName, firewallConfig(&req))
	finishFirewallWrite(w, r, err)
}

func finishFirewallWrite(w http.ResponseWriter, r *http.Request, err error) {
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteComputeOperation(w, r, hostOf(r))
}

func firewallConfig(req *firewallRequest) *netdriver.GCPFirewallConfig {
	return &netdriver.GCPFirewallConfig{
		Name:                  req.Name,
		Description:           req.Description,
		Network:               req.Network,
		Priority:              req.Priority,
		Direction:             req.Direction,
		Allowed:               firewallRulesFrom(req.Allowed),
		Denied:                firewallRulesFrom(req.Denied),
		SourceRanges:          req.SourceRanges,
		DestinationRanges:     req.DestinationRanges,
		SourceTags:            req.SourceTags,
		TargetTags:            req.TargetTags,
		SourceServiceAccounts: req.SourceServiceAccounts,
		TargetServiceAccounts: req.TargetServiceAccounts,
		LogConfig:             (*netdriver.GCPFirewallLogConfig)(req.LogConfig),
		Disabled:              req.Disabled,
		ClearFields:           slices.Sorted(maps.Keys(req.nulls)),
	}
}

// firewallRulesFrom keeps an absent list nil: a patch reads it as unchanged.
func firewallRulesFrom(in []firewallRule) []netdriver.GCPFirewallRule {
	if in == nil {
		return nil
	}

	out := make([]netdriver.GCPFirewallRule, 0, len(in))
	for _, r := range in {
		out = append(out, netdriver.GCPFirewallRule{Protocol: r.IPProtocol, Ports: r.Ports})
	}

	return out
}

func toFirewallRules(in []netdriver.GCPFirewallRule) []firewallRule {
	out := make([]firewallRule, 0, len(in))
	for _, r := range in {
		out = append(out, firewallRule{IPProtocol: r.Protocol, Ports: r.Ports})
	}

	return out
}

func toFirewallResponse(f *netdriver.GCPFirewall, project, host string) firewallResponse {
	return firewallResponse{
		Kind:                  "compute#firewall",
		ID:                    numericID(f.ID),
		Name:                  f.Name,
		Network:               gcprest.SelfLink(host, project, gcprest.ScopeGlobal, "", resourceNetworks, f.Network),
		Description:           f.Description,
		Priority:              f.Priority,
		Direction:             f.Direction,
		Allowed:               toFirewallRules(f.Allowed),
		Denied:                toFirewallRules(f.Denied),
		SourceRanges:          f.SourceRanges,
		DestinationRanges:     f.DestinationRanges,
		SourceTags:            f.SourceTags,
		TargetTags:            f.TargetTags,
		SourceServiceAccounts: f.SourceServiceAccounts,
		TargetServiceAccounts: f.TargetServiceAccounts,
		LogConfig:             (*firewallLogConfig)(f.LogConfig),
		Disabled:              f.Disabled,
		SelfLink:              gcprest.SelfLink(host, project, gcprest.ScopeGlobal, "", "firewalls", f.Name),
		CreationTimestamp:     createdStamp(f.CreatedAt),
	}
}
