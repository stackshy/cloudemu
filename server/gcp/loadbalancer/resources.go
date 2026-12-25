package loadbalancer

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	providerlb "github.com/stackshy/cloudemu/v2/providers/gcp/loadbalancer"
	"github.com/stackshy/cloudemu/v2/server/wire/gcplist"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

// GCP Compute Load Balancing resources that the portable LoadBalancer model
// can't express: healthChecks and urlMaps (global) and targetPools (regional).
// They are stored verbatim through the GCPComputeResourceStore optional
// capability and re-emitted with server-injected identity so every field the
// client sent round-trips (create → read/list → delete), which is all Terraform
// and the compute SDK need to provision an L4/L7 load balancer.
const (
	resourceHealthChecks = "healthChecks"
	resourceTargetPools  = "targetPools"
	resourceURLMaps      = "urlMaps"
)

// resourceKind maps a collection to its compute#… item kind.
//
//nolint:gochecknoglobals // immutable lookup table, not mutable state
var resourceKind = map[string]string{
	resourceHealthChecks:         "compute#healthCheck",
	resourceTargetPools:          "compute#targetPool",
	resourceURLMaps:              "compute#urlMap",
	resourceBackendBuckets:       "compute#backendBucket",
	resourceServiceAttachments:   "compute#serviceAttachment",
	resourceTargetHTTPProxies:    "compute#targetHttpProxy",
	resourceTargetHTTPSProxies:   "compute#targetHttpsProxy",
	resourceSslCertificates:      "compute#sslCertificate",
	resourceInstanceGroups:       "compute#instanceGroup",
	resourceRegionInstanceGroups: "compute#instanceGroup",
	resourceNEGs:                 "compute#networkEndpointGroup",
	resourceSecurityPolicies:     "compute#securityPolicy",
	resourceSslPolicies:          "compute#sslPolicy",
	resourceTargetTCPProxies:     "compute#targetTcpProxy",
	resourceTargetSSLProxies:     "compute#targetSslProxy",
	resourceTargetGRPCProxies:    "compute#targetGrpcProxy",
	resourceTargetInstances:      "compute#targetInstance",
	resourceHTTPHealthChecks:     "compute#httpHealthCheck",
	resourceHTTPSHealthChecks:    "compute#httpsHealthCheck",
}

// gcpStore returns the store capability, or false when the backing driver does
// not implement it (non-GCP driver wired in by mistake).
func (h *Handler) gcpStore() (lbdriver.GCPComputeResourceStore, bool) {
	s, ok := h.lb.(lbdriver.GCPComputeResourceStore)

	return s, ok
}

// scopeKeyOf collapses a parsed path's scope to the store scope key: "global"
// for global resources, the region name for regional ones.
//
//nolint:gocritic // rp is a request-scoped value
func scopeKeyOf(rp gcprest.ResourcePath) string {
	if rp.Scope == gcprest.ScopeGlobal {
		return gcprest.ScopeGlobal
	}

	return rp.ScopeName
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) routeGCPResource(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if rp.ResourceName == "" {
		switch r.Method {
		case http.MethodPost:
			h.insertGCPResource(w, r, rp)
		case http.MethodGet:
			h.listGCPResource(w, r, rp)
		default:
			gcprest.WriteError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
		}

		return
	}

	if rp.Action != "" {
		h.routeResourceAction(w, r, rp)
		return
	}

	switch r.Method {
	case http.MethodGet:
		h.getGCPResource(w, r, rp)
	case http.MethodPatch:
		h.mutateGCPResource(w, r, rp, true)
	case http.MethodPut:
		h.mutateGCPResource(w, r, rp, false)
	case http.MethodDelete:
		h.deleteGCPResource(w, r, rp)
	default:
		gcprest.WriteError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
	}
}

// mutateGCPResource serves compute *.patch (merge=true) and *.update
// (merge=false) for the opaque resources. Patch merges the request body's
// members onto the stored body; update replaces the body wholesale. Both return
// a DONE Operation, matching real GCP, so Terraform apply-on-change succeeds
// instead of hitting a 405.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) mutateGCPResource(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath, merge bool) {
	var body map[string]any
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	if err := h.validateGCPResourceRefs(r.Context(), rp, body); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	mustMatch := rp.ResourceType == resourceSslPolicies || rp.ResourceType == resourceTargetGRPCProxies
	if fp, _ := body[fieldFingerprint].(string); mustMatch && fp == "" {
		writeConditionNotMet(w, "Fingerprint either invalid or resource has changed")
		return
	}

	verb := opUpdate
	if merge {
		verb = opPatch
	}

	h.editGCPResource(w, r, rp, verb, func(res *lbdriver.GCPResource) { applyBody(res, body, merge) })
}

// editGCPResource runs mutate on a stored resource and answers with a DONE
// operation of type verb.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) editGCPResource(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath, verb string,
	mutate func(*lbdriver.GCPResource),
) {
	store, ok := h.gcpStore()
	if !ok {
		gcprest.WriteError(w, http.StatusNotImplemented, "notImplemented", "load balancer driver has no GCP resource store")
		return
	}

	if err := store.UpdateGCPResource(r.Context(), rp.ResourceType, scopeKeyOf(rp), rp.ResourceName, mutate); err != nil {
		writeResourceErr(w, err)
		return
	}

	h.writeResourceOp(w, r, rp, verb)
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) writeResourceOp(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath, verb string) {
	op := h.ops.RecordDone(hostOf(r), rp.Project, rp.Scope, rp.ScopeName, rp.ResourceType, rp.ResourceName, verb)
	gcprest.WriteJSON(w, http.StatusOK, op)
}

// writeResourceErr maps a stale fingerprint to GCP's 412.
func writeResourceErr(w http.ResponseWriter, err error) {
	if errors.Is(err, lbdriver.ErrGCPFingerprintMismatch) {
		writeConditionNotMet(w, "Fingerprint either invalid or resource has changed")
		return
	}

	gcprest.WriteCErr(w, err)
}

// applyBody merges (patch) or replaces (update) a stored resource's body with
// the request body, always preserving the resource name so a body that omits or
// changes it can't orphan the record from its store key. A patch member sent as
// null is removed. A replace keeps the server's reserved members.
func applyBody(res *lbdriver.GCPResource, body map[string]any, merge bool) {
	if !merge || res.Body == nil {
		kept := map[string]any{}

		for k, v := range res.Body {
			if strings.HasPrefix(k, reservedBodyPrefix) {
				kept[k] = v
			}
		}

		res.Body = kept
	}

	for k, v := range body {
		if strings.HasPrefix(k, reservedBodyPrefix) {
			continue
		}

		if v == nil {
			delete(res.Body, k)
			continue
		}

		res.Body[k] = v
	}

	res.Body["name"] = res.Name
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) insertGCPResource(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	store, ok := h.gcpStore()
	if !ok {
		gcprest.WriteError(w, http.StatusNotImplemented, "notImplemented", "load balancer driver has no GCP resource store")
		return
	}

	var body map[string]any
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	name, _ := body["name"].(string)
	if name == "" {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "name required")
		return
	}

	if isInstanceGroupCollection(rp.ResourceType) {
		h.groupMu.Lock()
		defer h.groupMu.Unlock()
	}

	if _, managed := h.getManagedInstanceGroup(r.Context(), rp.Scope, rp.ResourceType, scopeKeyOf(rp), name); managed {
		gcprest.WriteError(w, http.StatusConflict, "alreadyExists",
			"The resource 'projects/"+rp.Project+"/"+listScopeSegment(rp)+"/"+rp.ResourceType+"/"+name+"' already exists")
		return
	}

	if err := h.validateGCPResourceRefs(r.Context(), rp, body); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	res := lbdriver.GCPResource{
		Collection:        rp.ResourceType,
		Scope:             scopeKeyOf(rp),
		Name:              name,
		ID:                numericID(rp.ResourceType + "/" + name),
		CreationTimestamp: time.Now().UTC().Format(time.RFC3339),
		Body:              body,
	}

	if err := store.PutGCPResource(r.Context(), res); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	op := h.ops.RecordDone(hostOf(r), rp.Project, rp.Scope, rp.ScopeName, rp.ResourceType, name, "insert")
	gcprest.WriteJSON(w, http.StatusOK, op)
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) getGCPResource(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	store, ok := h.gcpStore()
	if !ok {
		gcprest.WriteError(w, http.StatusNotImplemented, "notImplemented", "load balancer driver has no GCP resource store")
		return
	}

	res, err := store.GetGCPResource(r.Context(), rp.ResourceType, scopeKeyOf(rp), rp.ResourceName)
	if err != nil {
		if cerrors.IsNotFound(err) {
			if igm, ok := h.getManagedInstanceGroup(r.Context(), rp.Scope, rp.ResourceType, scopeKeyOf(rp), rp.ResourceName); ok {
				gcprest.WriteJSON(w, http.StatusOK, managedInstanceGroupJSON(&igm, rp, hostOf(r)))
				return
			}
		}

		gcprest.WriteCErr(w, err)

		return
	}

	gcprest.WriteJSON(w, http.StatusOK, gcpResourceJSON(res, rp, hostOf(r)))
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) listGCPResource(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	store, ok := h.gcpStore()
	if !ok {
		gcprest.WriteError(w, http.StatusNotImplemented, "notImplemented", "load balancer driver has no GCP resource store")
		return
	}

	items, err := store.ListGCPResources(r.Context(), rp.ResourceType, scopeKeyOf(rp))
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	host := hostOf(r)
	all := make([]map[string]any, 0, len(items))

	for i := range items {
		scope := rp
		scope.ResourceName = items[i].Name
		all = append(all, gcpResourceJSON(&items[i], scope, host))
	}

	if isInstanceGroupCollection(rp.ResourceType) {
		all = append(all, h.listManagedInstanceGroupItems(r.Context(), rp, host)...)
	}

	writeGCPResourceMapList(w, r, rp, all)
}

// gcpResourceListResponse is the compute#…List envelope for the generic
// resource collections.
type gcpResourceListResponse struct {
	Kind          string           `json:"kind"`
	ID            string           `json:"id"`
	Items         []map[string]any `json:"items"`
	NextPageToken string           `json:"nextPageToken,omitempty"`
	SelfLink      string           `json:"selfLink"`
}

// writeGCPResourceList filters, sorts, paginates (maxResults/pageToken) and
// writes a compute#…List envelope over items of rp's collection. The filter
// runs over each item's wire JSON, so any field the resource returns can be
// filtered on.
//
//nolint:gocritic // rp is a request-scoped value
func writeGCPResourceList(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath, items []lbdriver.GCPResource) {
	host := hostOf(r)
	all := make([]map[string]any, 0, len(items))

	for i := range items {
		scope := rp
		scope.ResourceName = items[i].Name
		all = append(all, gcpResourceJSON(&items[i], scope, host))
	}

	writeGCPResourceMapList(w, r, rp, all)
}

//nolint:gocritic // rp is a request-scoped value
func writeGCPResourceMapList(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath, all []map[string]any) {
	host := hostOf(r)

	page, next, ok := gcplist.FilterPage(w, r, all, nameOfItem)
	if !ok {
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, gcpResourceListResponse{
		Kind:          resourceKind[rp.ResourceType] + "List",
		ID:            "projects/" + rp.Project + "/" + listScopeSegment(rp) + "/" + rp.ResourceType,
		Items:         page,
		NextPageToken: next,
		SelfLink:      gcprest.SelfLink(host, rp.Project, rp.Scope, rp.ScopeName, rp.ResourceType, ""),
	})
}

func nameOfItem(m map[string]any) string {
	name, _ := m["name"].(string)
	return name
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) deleteGCPResource(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	store, ok := h.gcpStore()
	if !ok {
		gcprest.WriteError(w, http.StatusNotImplemented, "notImplemented", "load balancer driver has no GCP resource store")
		return
	}

	if isInstanceGroupCollection(rp.ResourceType) {
		h.groupMu.Lock()
		defer h.groupMu.Unlock()
	}

	if _, managed := h.getManagedInstanceGroup(r.Context(), rp.Scope, rp.ResourceType, scopeKeyOf(rp), rp.ResourceName); managed {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid",
			"The instance group '"+rp.ResourceName+"' is managed by an instance group manager and cannot be deleted directly.")
		return
	}

	// Real GCP refuses to delete a resource still referenced by another (400
	// resourceInUseByAnotherResource); deleting it here would orphan the
	// dependent: a backend service pointing at a missing health check, a target
	// proxy at a missing url-map, an https proxy at a missing certificate, a
	// backend service at a missing instance group, or a forwarding rule at a
	// missing proxy.
	if ref := h.gcpResourceInUse(r.Context(), rp); ref != "" {
		gcprest.WriteError(w, http.StatusBadRequest, reasonResourceInUse,
			"The "+singularOf(rp.ResourceType)+" resource '"+rp.ResourceName+"' is already being used by '"+ref+"'")

		return
	}

	if err := store.DeleteGCPResource(r.Context(), rp.ResourceType, scopeKeyOf(rp), rp.ResourceName); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	op := h.ops.RecordDone(hostOf(r), rp.Project, rp.Scope, rp.ScopeName, rp.ResourceType, rp.ResourceName, "delete")
	gcprest.WriteJSON(w, http.StatusOK, op)
}

// gcpResourceJSON re-emits a stored resource: the verbatim body with server
// identity (kind/id/selfLink/creationTimestamp) layered on top.
//
//nolint:gocritic // rp is a request-scoped value
func gcpResourceJSON(res *lbdriver.GCPResource, rp gcprest.ResourcePath, host string) map[string]any {
	// Size hint from the body alone: adding to a caller-sized length is an
	// unchecked addition, and the map grows for the few server-injected members.
	out := make(map[string]any, len(res.Body))

	for k, v := range res.Body {
		// Reserved internal members (e.g. instance-group membership) are stored in
		// the body but must never leak onto the wire. They are not real GCP fields.
		if strings.HasPrefix(k, reservedBodyPrefix) {
			continue
		}

		out[k] = v
	}

	// Records restored from an older snapshot may still hold a certificate key.
	if res.Collection == resourceSslCertificates {
		delete(out, "privateKey")

		if self, ok := out["selfManaged"].(map[string]any); ok {
			self = maps.Clone(self)
			delete(self, "privateKey")
			out["selfManaged"] = self
		}
	}

	out["kind"] = resourceKind[res.Collection]
	out["id"] = res.ID
	out["name"] = res.Name
	out["creationTimestamp"] = res.CreationTimestamp
	out["selfLink"] = gcprest.SelfLink(host, rp.Project, rp.Scope, rp.ScopeName, res.Collection, res.Name)

	switch rp.Scope {
	case gcprest.ScopeRegions:
		out["region"] = host + "/compute/v1/projects/" + rp.Project + "/regions/" + rp.ScopeName
	case gcprest.ScopeZones:
		out["zone"] = host + "/compute/v1/projects/" + rp.Project + "/zones/" + rp.ScopeName
	}

	// An instance group or network endpoint group reports its member count as
	// size, so a client sees membership changes without listing them.
	switch res.Collection {
	case resourceInstanceGroups, resourceRegionInstanceGroups:
		out["size"] = len(membersOf(res.Body))
	case resourceNEGs:
		endpoints, _ := res.Body[providerlb.GCPEndpointsKey].([]any)
		out["size"] = len(endpoints)
	}

	return out
}

// healthCheckInUse returns the name of a backend service whose healthChecks[]
// references the health check being deleted, or "" when none does. Refs are
// matched on the scope they name, so a regional backend service using a global
// check pins it, and a same-named check in another scope does not.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) healthCheckInUse(ctx context.Context, rp gcprest.ResourcePath) string {
	tgs, err := h.lb.DescribeTargetGroups(ctx, nil)
	if err != nil {
		return ""
	}

	scope := scopeKeyOf(rp)

	for i := range tgs {
		refs := tgs[i].Tags[bsHealthChecksTag]
		if refs == "" {
			continue
		}

		for _, ref := range strings.Split(refs, ",") {
			if lastPathSegment(ref) == rp.ResourceName && hcRefScope(ref, tgs[i].Tags[bsScopeTag]) == scope &&
				refInProject(ref, rp.Project) {
				return displayName(tgs[i].Tags, bsNameTag, tgs[i].Name)
			}
		}
	}

	return ""
}

// lastPathSegment returns the trailing name of a GCP self-link or relative
// reference (e.g. ".../global/healthChecks/hc1" → "hc1"), or the input when it
// has no separator.
func lastPathSegment(ref string) string {
	if idx := strings.LastIndex(ref, "/"); idx >= 0 {
		return ref[idx+1:]
	}

	return ref
}

// listScopeSegment renders the scope path segment used in a list envelope's id.
//
//nolint:gocritic // rp is a request-scoped value
func listScopeSegment(rp gcprest.ResourcePath) string {
	if rp.Scope == gcprest.ScopeGlobal {
		return gcprest.ScopeGlobal
	}

	// rp.Scope is already the collection segment ("zones" or "regions"); use it
	// verbatim so a zonal list envelope's id isn't mislabeled as "regions/...".
	return rp.Scope + "/" + rp.ScopeName
}
