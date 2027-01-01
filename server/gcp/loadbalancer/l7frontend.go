package loadbalancer

// External L7 HTTP(S) load-balancer front-end chain:
//
//	forwardingRule → targetHttp(s)Proxy → urlMap → backendService → instanceGroup
//
// The three front-end resource types (targetHttpProxies, targetHttpsProxies,
// sslCertificates) and the instance-group backends (instanceGroups,
// regionInstanceGroups) have no cross-provider driver model, so they reuse the
// same opaque GCPComputeResourceStore path as healthChecks/urlMaps/targetPools:
// the decoded insert body round-trips verbatim, with server identity layered on
// read. On top of plain CRUD they add the L7 action verbs a real user calls to
// wire the chain: setUrlMap / setSslCertificates on a proxy, and
// addInstances / removeInstances / listInstances on an instance group.

import (
	"net/http"
	"sort"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

// L7 front-end and instance-group collections served through the opaque store.
const (
	resourceTargetHTTPProxies    = "targetHttpProxies"
	resourceTargetHTTPSProxies   = "targetHttpsProxies"
	resourceSslCertificates      = "sslCertificates"
	resourceInstanceGroups       = "instanceGroups"
	resourceRegionInstanceGroups = "regionInstanceGroups"
)

// POST action verbs on a named L7 resource.
const (
	actionSetURLMap          = "setUrlMap"
	actionSetSslCertificates = "setSslCertificates"
	actionAddInstances       = "addInstances"
	actionRemoveInstances    = "removeInstances"
	actionListInstances      = "listInstances"
)

// Reserved body members and the field keys the opaque L7 resources use.
const (
	// reservedBodyPrefix marks stored body members that must never be emitted on
	// the wire (they are not real GCP fields). gcpResourceJSON strips them.
	reservedBodyPrefix = "cloudemu:"
	// igMembersKey holds an instance group's membership (a list of instance URLs)
	// inside the opaque body. Stripped from every response by gcpResourceJSON.
	igMembersKey = lbdriver.GCPInstanceGroupMembersKey
	// fieldURLMap / fieldSslCertificates are the proxy body members the setUrlMap
	// and setSslCertificates actions mutate.
	fieldURLMap          = "urlMap"
	fieldSslCertificates = "sslCertificates"
)

// instanceRef is one entry of an addInstances/removeInstances body's instances[].
type instanceRef struct {
	Instance string `json:"instance,omitempty"`
}

// instancesRequest is the addInstances/removeInstances request body.
type instancesRequest struct {
	Instances []instanceRef `json:"instances,omitempty"`
}

// mutateInstanceGroupMembers applies compute.instanceGroups.addInstances /
// removeInstances by editing the instance group's membership stored in its
// opaque body. Membership drives backendServices.getHealth and the group's
// reported size.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) mutateInstanceGroupMembers(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath, add bool) {
	store, ok := h.gcpStore()
	if !ok {
		gcprest.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "load balancer driver has no GCP resource store"))
		return
	}

	var req instancesRequest
	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	changed := make([]string, 0, len(req.Instances))

	for i := range req.Instances {
		if req.Instances[i].Instance != "" {
			changed = append(changed, req.Instances[i].Instance)
		}
	}

	err := store.UpdateGCPResource(r.Context(), rp.ResourceType, scopeKeyOf(rp), rp.ResourceName,
		func(res *lbdriver.GCPResource) {
			if res.Body == nil {
				res.Body = map[string]any{}
			}

			res.Body[igMembersKey] = toAnySlice(applyMembership(membersOf(res.Body), changed, add))
		})
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteComputeOperation(w, r, hostOf(r))
}

// listInstanceGroupInstances serves compute.instanceGroups.listInstances,
// returning the group's members as a compute#instanceGroupsListInstances
// envelope (each member's instance URL), the shape the SDK iterator reads.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) listInstanceGroupInstances(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	store, ok := h.gcpStore()
	if !ok {
		gcprest.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "load balancer driver has no GCP resource store"))
		return
	}

	res, err := store.GetGCPResource(r.Context(), rp.ResourceType, scopeKeyOf(rp), rp.ResourceName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	members := membersOf(res.Body)

	items := make([]map[string]any, 0, len(members))
	for _, m := range members {
		items = append(items, map[string]any{"instance": m, "status": "RUNNING"})
	}

	envelope := map[string]any{
		"kind":     "compute#instanceGroupsListInstances",
		"id":       "projects/" + rp.Project + "/" + listScopeSegment(rp) + "/instanceGroups/" + rp.ResourceName,
		"items":    items,
		"selfLink": gcprest.SelfLink(hostOf(r), rp.Project, rp.Scope, rp.ScopeName, rp.ResourceType, rp.ResourceName),
	}

	gcprest.WriteJSON(w, http.StatusOK, envelope)
}

// applyMembership adds or removes changed from current, preserving order and
// deduplicating on add.
func applyMembership(current, changed []string, add bool) []string {
	if add {
		return dedupeAppend(current, changed)
	}

	drop := make(map[string]struct{}, len(changed))
	for _, c := range changed {
		drop[c] = struct{}{}
	}

	out := make([]string, 0, len(current))

	for _, c := range current {
		if _, ok := drop[c]; !ok {
			out = append(out, c)
		}
	}

	return out
}

// dedupeAppend appends each of add to base, skipping values already present.
func dedupeAppend(base, add []string) []string {
	seen := make(map[string]struct{}, len(base))
	for _, b := range base {
		seen[b] = struct{}{}
	}

	out := base

	for _, a := range add {
		if _, ok := seen[a]; ok {
			continue
		}

		seen[a] = struct{}{}

		out = append(out, a)
	}

	return out
}

// membersOf reads an instance group's stored membership, tolerating both the
// []string set in-process and the []any produced by a JSON round-trip (persist).
func membersOf(body map[string]any) []string {
	raw, ok := body[igMembersKey]
	if !ok {
		return nil
	}

	switch v := raw.(type) {
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))

		for _, e := range v {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}

		return out
	default:
		return nil
	}
}

// toAnySlice widens a []string to []any so it survives snapshot JSON encoding
// the same way a client-supplied list would.
func toAnySlice(in []string) []any {
	out := make([]any, len(in))
	for i, s := range in {
		out[i] = s
	}

	return out
}

// sortedMembers returns a stable-ordered copy of an instance group's members
// for deterministic health reporting.
func sortedMembers(members []string) []string {
	out := append([]string(nil), members...)
	sort.Strings(out)

	return out
}
