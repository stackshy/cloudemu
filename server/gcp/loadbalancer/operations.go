package loadbalancer

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	providerlb "github.com/stackshy/cloudemu/v2/providers/gcp/loadbalancer"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpiam"
	"github.com/stackshy/cloudemu/v2/server/wire/gcplist"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// --- backend services (target groups) ---

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) insertBackendService(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	var req backendServiceRequest

	raw, ok := h.decodeWithRaw(w, r, resourceBackendServices, true, &req)
	if !ok {
		return
	}

	if req.Name == "" {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "name required")
		return
	}

	if _, err := h.findTGByName(r.Context(), rp, req.Name); conflictIfExists(w, err, "backend service "+req.Name+" already exists") {
		return
	}

	if err := h.validateHealthCheckRefs(r.Context(), rp, req.LoadBalancingScheme, req.HealthChecks); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if err := h.validateBackendRefs(r.Context(), req.Backends); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	tags := backendServiceTags(&req)
	mergeBackendServiceExtras(tags, raw)

	tags[bsNameTag] = req.Name
	tags[bsScopeTag] = scopeKeyOf(rp)

	if req.Network != "" {
		tags[bsNetworkTag] = req.Network
	}

	if _, err := h.lb.CreateTargetGroup(r.Context(), lbdriver.TargetGroupConfig{
		// A scope-prefixed driver name keeps a global and a regional backend
		// service of the same name in distinct store slots (the driver keys by
		// name); the client-facing name is preserved in bsNameTag.
		Name:     scopedDriverName(rp, req.Name),
		Protocol: req.Protocol,
		Port:     req.Port,
		// The driver TargetGroup can't hold these GCP fields, so round-trip them
		// through tags rather than dropping them on read.
		Tags: tags,
	}); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	op := h.ops.RecordDone(hostOf(r), rp.Project, rp.Scope, rp.ScopeName,
		resourceBackendServices, req.Name, "insert")

	gcprest.WriteJSON(w, http.StatusOK, op)
}

// patchBackendService applies compute.backendServices.patch: it merges the
// request's members onto the existing backend service and returns a DONE
// Operation.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) patchBackendService(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	h.writeBackendServiceChange(w, r, rp, opPatch, applyBackendServicePatch)
}

// writeBackendServiceChange runs a patch or update through the provider.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) writeBackendServiceChange(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath, opType string,
	change func(*lbdriver.TargetGroupInfo, *backendServiceRequest, map[string]any) bool,
) {
	patcher, ok := h.lb.(lbdriver.GCPBackendServicePatcher)
	if !ok {
		gcprest.WriteError(w, http.StatusNotImplemented, "notImplemented", "load balancer driver cannot patch backend services")
		return
	}

	var req backendServiceRequest

	raw, ok := h.decodeWithRaw(w, r, resourceBackendServices, false, &req)
	if !ok {
		return
	}

	if opType == opUpdate && req.Fingerprint == "" {
		writeConditionNotMet(w, "Fingerprint either invalid or resource has changed")
		return
	}

	if err := h.validateBackendServicePatch(r.Context(), rp, &req); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	stale := false

	err := patcher.PatchGCPBackendService(r.Context(), scopedDriverName(rp, rp.ResourceName), func(tg *lbdriver.TargetGroupInfo) {
		stale = change(tg, &req, raw)
	})

	switch {
	case err != nil:
		writeBackendServiceErr(w, rp, err)
		return
	case stale:
		writeConditionNotMet(w, "Fingerprint either invalid or resource has changed")
		return
	}

	op := h.ops.RecordDone(hostOf(r), rp.Project, rp.Scope, rp.ScopeName,
		resourceBackendServices, rp.ResourceName, opType)

	gcprest.WriteJSON(w, http.StatusOK, op)
}

// validateBackendServicePatch checks the health check and backend references a
// backend-service patch carries, judging health check scope by the stored scheme.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) validateBackendServicePatch(ctx context.Context, rp gcprest.ResourcePath, req *backendServiceRequest) error {
	if err := h.validateHealthCheckRefs(ctx, rp, h.storedBSScheme(ctx, rp, req.LoadBalancingScheme),
		req.HealthChecks); err != nil {
		return err
	}

	return h.validateBackendRefs(ctx, req.Backends)
}

// applyBackendServicePatch merges req onto tg and bumps its generation. It
// reports true, leaving tg untouched, when req carries a stale fingerprint.
func applyBackendServicePatch(tg *lbdriver.TargetGroupInfo, req *backendServiceRequest, raw map[string]any) bool {
	if req.Fingerprint != "" && !providerlb.SameFingerprint(req.Fingerprint, generationFingerprint(tg.Name, tg.Tags, bsGenerationTag)) {
		return true
	}

	if req.Protocol != "" {
		tg.Protocol = req.Protocol
	}

	if req.Port != 0 {
		tg.Port = req.Port
	}

	if tg.Tags == nil {
		tg.Tags = map[string]string{}
	}

	mergeBackendServiceTags(tg.Tags, req)
	mergeBackendServiceExtras(tg.Tags, raw)
	bumpGeneration(tg.Tags, bsGenerationTag)

	return false
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) getBackendService(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	tg, err := h.findTGByName(r.Context(), rp, rp.ResourceName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, backendServiceJSON(tg, rp, hostOf(r)))
}

// getBackendServiceHealth serves compute.backendServices.getHealth: POST
// .../backendServices/{bs}/getHealth with a ResourceGroupReference body. The
// backend service must exist (404 otherwise). It reports HEALTHY for each
// instance actually registered in the referenced instance group (via
// addInstances), so a real user sees the members they added; when the group has
// no resolvable members it falls back to reporting the group itself as HEALTHY,
// preserving a valid BackendServiceGroupHealth shape.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) getBackendServiceHealth(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if _, err := h.findTGByName(r.Context(), rp, rp.ResourceName); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	var req resourceGroupReference
	if r.ContentLength != 0 && !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	resp := backendServiceGroupHealth{Kind: "compute#backendServiceGroupHealth"}
	if req.Group != "" {
		resp.HealthStatus = h.groupHealthStatus(r.Context(), req.Group)
	}

	gcprest.WriteJSON(w, http.StatusOK, resp)
}

// groupHealthStatus resolves an instance group reference to a HEALTHY entry per
// registered member; when the group is unknown or empty it reports the group
// reference itself as HEALTHY so the response is never empty for a named group.
func (h *Handler) groupHealthStatus(ctx context.Context, group string) []healthStatus {
	members := h.instanceGroupMembers(ctx, group)
	if len(members) == 0 {
		return []healthStatus{{HealthState: healthStateHealthy, Instance: group}}
	}

	out := make([]healthStatus, 0, len(members))
	for _, m := range members {
		out = append(out, healthStatus{HealthState: healthStateHealthy, Instance: m})
	}

	return out
}

// instanceGroupMembers resolves an instance-group reference (a zonal or regional
// self-link / relative path) to its registered instance URLs, or nil when the
// group is not an instance group this handler stores.
func (h *Handler) instanceGroupMembers(ctx context.Context, group string) []string {
	store, ok := h.gcpStore()
	if !ok {
		return nil
	}

	collection, location, name := parseGroupRef(group)
	if collection == "" || collection == resourceNEGs || !refInProject(group, scope.ProjectOr(ctx, "")) {
		return nil
	}

	res, err := store.GetGCPResource(ctx, collection, location, name)
	if err != nil {
		return nil
	}

	return sortedMembers(membersOf(res.Body))
}

// parseGroupRef splits a backend group reference into (collection, scope,
// name). A ".../zones/{z}/instanceGroups/{n}" reference maps to the zonal
// instanceGroups collection, ".../regions/{r}/instanceGroups/{n}" to
// regionInstanceGroups, and a ".../networkEndpointGroups/{n}" reference in any
// scope to networkEndpointGroups. Any other shape returns "".
func parseGroupRef(ref string) (collection, scope, name string) {
	parts := strings.Split(ref, "/")

	for i := 0; i+2 < len(parts); i++ {
		if parts[i] == gcprest.ScopeGlobal && parts[i+1] == resourceNEGs {
			return resourceNEGs, gcprest.ScopeGlobal, parts[i+2]
		}

		if i+3 >= len(parts) || (parts[i] != gcprest.ScopeZones && parts[i] != gcprest.ScopeRegions) {
			continue
		}

		switch {
		case parts[i+2] == resourceNEGs:
			return resourceNEGs, parts[i+1], parts[i+3]
		case parts[i+2] != resourceInstanceGroups:
		case parts[i] == gcprest.ScopeZones:
			return resourceInstanceGroups, parts[i+1], parts[i+3]
		default:
			return resourceRegionInstanceGroups, parts[i+1], parts[i+3]
		}
	}

	return "", "", ""
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) listBackendServices(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	tgs, err := h.lb.DescribeTargetGroups(r.Context(), nil)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	host := hostOf(r)
	scopeKey := scopeKeyOf(rp)
	items := make([]map[string]any, 0, len(tgs))

	for i := range tgs {
		// A global list must not leak regional backend services (and vice versa),
		// so select only this scope's records before filtering by name.
		if tgs[i].Tags[bsScopeTag] != scopeKey {
			continue
		}

		items = append(items, backendServiceJSON(&tgs[i], rp, host))
	}

	page, next, ok := gcplist.FilterPage(w, r, items, nameOfItem)
	if !ok {
		return
	}

	out := backendServiceListResponse{
		Kind:          "compute#backendServiceList",
		ID:            "projects/" + rp.Project + "/" + listScopeSegment(rp) + "/backendServices",
		Items:         page,
		NextPageToken: next,
		SelfLink:      gcprest.SelfLink(host, rp.Project, rp.Scope, rp.ScopeName, resourceBackendServices, ""),
	}

	gcprest.WriteJSON(w, http.StatusOK, out)
}

//nolint:gocritic,dupl // rp is a request-scoped value; CRUD delete shape is duplicate-by-design across resource types
func (h *Handler) deleteBackendService(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	tg, err := h.findTGByName(r.Context(), rp, rp.ResourceName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	// Real GCP refuses to delete a backend service still referenced by a
	// forwarding rule or a url-map (400 resourceInUseByAnotherResource); deleting
	// it here would orphan the dependent (a dangling listener, or a url-map whose
	// service no longer resolves).
	if ref := h.backendServiceInUse(r.Context(), rp, rp.ResourceName, tg.ARN); ref != "" {
		gcprest.WriteError(w, http.StatusBadRequest, reasonResourceInUse,
			"The backend_service resource '"+rp.ResourceName+"' is already being used by '"+ref+"'")

		return
	}

	if err := h.lb.DeleteTargetGroup(r.Context(), tg.ARN); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	h.iam.Delete(gcpiam.ComputeName(rp))

	op := h.ops.RecordDone(hostOf(r), rp.Project, rp.Scope, rp.ScopeName,
		resourceBackendServices, rp.ResourceName, "delete")

	gcprest.WriteJSON(w, http.StatusOK, op)
}

// --- forwarding rules (load balancers) ---

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) insertForwardingRule(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	var req forwardingRuleRequest

	if _, ok := h.decodeWithRaw(w, r, resourceForwardingRules, true, &req); !ok {
		return
	}

	if req.Name == "" {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "name required")
		return
	}

	if _, err := h.findLBByName(r.Context(), rp, req.Name); conflictIfExists(w, err, "forwarding rule "+req.Name+" already exists") {
		return
	}

	if err := h.validateForwardingRuleInsert(r.Context(), rp, &req); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if err := h.assignForwardingRuleIP(r.Context(), rp, &req); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	tags := forwardingRuleTags(&req)
	tags[frProjectTag] = rp.Project
	tags[frNameTag] = req.Name
	tags[frScopeTag] = scopeKeyOf(rp)

	lb, err := h.lb.CreateLoadBalancer(r.Context(), lbdriver.LBConfig{
		// A scope-prefixed driver name keeps a global and a regional forwarding
		// rule of the same name distinct; the client-facing name lives in frNameTag.
		Name:   scopedDriverName(rp, req.Name),
		Type:   "network",
		Scheme: schemeFromRule(&req),
		// Round-trip the GCP forwarding-rule fields the driver LB can't model
		// (exact scheme, portRange, IPProtocol, IPAddress, target, …) through tags.
		Tags: tags,
	})
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	// A service-attachment consumer rule connects to its attachment, which
	// decides pscConnectionStatus. If the attachment vanished since validation
	// the rule is not left behind.
	if err := h.connectPSCEndpoint(r.Context(), rp, hostOf(r), &req, lb); err != nil {
		_ = h.lb.DeleteLoadBalancer(r.Context(), lb.ARN)

		if cerrors.IsNotFound(err) {
			err = invalidRefErr("target", req.Target, "serviceAttachment")
		}

		gcprest.WriteCErr(w, err)

		return
	}

	if err := h.linkForwardingRuleBackend(r.Context(), rp, &req, lb.ARN); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	op := h.ops.RecordDoneTarget(hostOf(r), rp.Project, rp.Scope, rp.ScopeName,
		resourceForwardingRules, req.Name, numericID(lb.ID), "insert")

	gcprest.WriteJSON(w, http.StatusOK, op)
}

// linkForwardingRuleBackend turns a rule's backendService reference into a
// listener linking the load balancer to that target group. A dangling reference
// to a non-existent backend service is an error (as in real GCP), and a failed
// link must not be swallowed into a phantom success.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) linkForwardingRuleBackend(ctx context.Context, rp gcprest.ResourcePath,
	req *forwardingRuleRequest, lbARN string,
) error {
	bsName := backendServiceName(req.BackendService)
	if bsName == "" {
		return nil
	}

	// An internal passthrough rule uses a backend service of its own project.
	if !refInProject(req.BackendService, rp.Project) {
		return invalidRefErr("backendService", req.BackendService, "backend service")
	}

	tg, err := h.findTGByName(ctx, rp, bsName)
	if err != nil {
		return err
	}

	_, err = h.lb.CreateListener(ctx, lbdriver.ListenerConfig{
		LBARN:          lbARN,
		Protocol:       req.IPProtocol,
		Port:           firstPort(req.PortRange),
		TargetGroupARN: tg.ARN,
	})

	return err
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) getForwardingRule(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	lb, err := h.findLBByName(r.Context(), rp, rp.ResourceName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, h.toForwardingRuleResponse(r.Context(), lb, rp, hostOf(r)))
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) listForwardingRules(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	lbs, err := h.lb.DescribeLoadBalancers(r.Context(), nil)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	host := hostOf(r)
	scopeKey := scopeKeyOf(rp)
	items := make([]forwardingRuleResponse, 0, len(lbs))

	for i := range lbs {
		if lbs[i].Tags[frScopeTag] != scopeKey {
			continue
		}

		items = append(items, h.toForwardingRuleResponse(r.Context(), &lbs[i], rp, host))
	}

	page, next, ok := gcplist.FilterPage(w, r, items, func(f forwardingRuleResponse) string { return f.Name })
	if !ok {
		return
	}

	out := forwardingRuleListResponse{
		Kind:          "compute#forwardingRuleList",
		ID:            "projects/" + rp.Project + "/" + listScopeSegment(rp) + "/forwardingRules",
		Items:         page,
		NextPageToken: next,
		SelfLink:      gcprest.SelfLink(host, rp.Project, rp.Scope, rp.ScopeName, resourceForwardingRules, ""),
	}

	gcprest.WriteJSON(w, http.StatusOK, out)
}

//nolint:gocritic,dupl // rp is a request-scoped value; CRUD delete shape is duplicate-by-design across resource types
func (h *Handler) deleteForwardingRule(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	lb, err := h.findLBByName(r.Context(), rp, rp.ResourceName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if err := h.lb.DeleteLoadBalancer(r.Context(), lb.ARN); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	h.disconnectPSCEndpoint(r.Context(), lb)

	op := h.ops.RecordDone(hostOf(r), rp.Project, rp.Scope, rp.ScopeName,
		resourceForwardingRules, rp.ResourceName, "delete")

	gcprest.WriteJSON(w, http.StatusOK, op)
}

// --- lookups + response shaping ---

// scopeSep separates the scope key from the client name in a scope-prefixed
// driver key. A NUL byte can't appear in a GCP resource name, so it can't
// collide with a legitimate name segment.
const scopeSep = "\x00"

// scopedDriverName maps a client-facing name to the scope-qualified name used
// as the driver's store key. Global resources keep their plain name (so
// existing global links stay stable); regional ones are prefixed with the
// region so a same-name global/regional pair does not collide.
//
//nolint:gocritic // rp is a request-scoped value
func scopedDriverName(rp gcprest.ResourcePath, name string) string {
	if rp.Scope == gcprest.ScopeGlobal {
		return name
	}

	return scopeKeyOf(rp) + scopeSep + name
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) findTGByName(ctx context.Context, rp gcprest.ResourcePath, name string) (*lbdriver.TargetGroupInfo, error) {
	tgs, err := h.lb.DescribeTargetGroups(ctx, nil)
	if err != nil {
		return nil, err
	}

	key := scopedDriverName(rp, name)
	for i := range tgs {
		if tgs[i].Name == key {
			return &tgs[i], nil
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound, "backend service %q not found", name)
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) findLBByName(ctx context.Context, rp gcprest.ResourcePath, name string) (*lbdriver.LBInfo, error) {
	lbs, err := h.lb.DescribeLoadBalancers(ctx, nil)
	if err != nil {
		return nil, err
	}

	key := scopedDriverName(rp, name)
	for i := range lbs {
		if lbs[i].Name == key {
			return &lbs[i], nil
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound, "forwarding rule %q not found", name)
}

//nolint:gocritic // rp is a request-scoped value
func toBackendServiceResponse(tg *lbdriver.TargetGroupInfo, rp gcprest.ResourcePath, host string) backendServiceResponse {
	name := displayName(tg.Tags, bsNameTag, tg.Name)
	resp := backendServiceResponse{
		Kind:     "compute#backendService",
		ID:       numericID(tg.ID),
		Name:     name,
		Protocol: tg.Protocol,
		Port:     tg.Port,
		SelfLink: gcprest.SelfLink(host, rp.Project, rp.Scope, rp.ScopeName, resourceBackendServices, name),
	}

	resp.Description = tg.Tags[bsDescriptionTag]
	resp.PortName = tg.Tags[bsPortNameTag]
	resp.LoadBalancingScheme = tg.Tags[bsSchemeTag]
	resp.SessionAffinity = tg.Tags[bsSessionAffinityTag]
	resp.CreationTimestamp = createdStamp(tg.CreatedTime, tg.Tags, bsCreationTag)
	// Real GCP always returns a fingerprint and changes it on every mutation, so
	// a patch carrying a stale one can be rejected.
	resp.Fingerprint = generationFingerprint(tg.Name, tg.Tags, bsGenerationTag)

	if rp.Scope == gcprest.ScopeRegions {
		resp.Region = regionLink(host, rp.Project, rp.ScopeName)
	}

	if ts := tg.Tags[bsTimeoutSecTag]; ts != "" {
		if n, err := strconv.Atoi(ts); err == nil {
			resp.TimeoutSec = n
		}
	}

	if hc := tg.Tags[bsHealthChecksTag]; hc != "" {
		resp.HealthChecks = strings.Split(hc, ",")
	}

	decodeJSONTag(tg.Tags, bsBackendsTag, &resp.Backends)
	decodeJSONTag(tg.Tags, bsConnDrainTag, &resp.ConnectionDraining)
	decodeJSONTag(tg.Tags, bsCdnPolicyTag, &resp.CdnPolicy)
	backendServiceKeyNames(tg.Tags, &resp)
	resp.EnableCDN = boolTag(tg.Tags, bsEnableCDNTag)
	resp.Network = tg.Tags[bsNetworkTag]

	return resp
}

// displayName returns the client-facing name stored in nameTag, falling back to
// the driver's own name when the tag is absent (legacy records).
func displayName(tags map[string]string, nameTag, fallback string) string {
	if n := tags[nameTag]; n != "" {
		return n
	}

	return fallback
}

// decodeJSONTag unmarshals a JSON-encoded reserved tag into out, leaving out
// untouched when the tag is absent.
func decodeJSONTag(tags map[string]string, key string, out any) {
	if s := tags[key]; s != "" {
		_ = json.Unmarshal([]byte(s), out)
	}
}

// encodeJSONTag stores v as a JSON string under key.
func encodeJSONTag(tags map[string]string, key string, v any) {
	if b, err := json.Marshal(v); err == nil {
		tags[key] = string(b)
	}
}

// boolTag reads a "true"/"false" reserved tag, returning nil when absent so an
// unset enableCDN stays omitted rather than defaulting to false.
func boolTag(tags map[string]string, key string) *bool {
	s, ok := tags[key]
	if !ok {
		return nil
	}

	v := s == "true"

	return &v
}

// Reserved tag keys carry the GCP backend-service fields the driver's target
// group can't model.
const (
	bsDescriptionTag     = "cloudemu:gcpBsDescription"
	bsPortNameTag        = "cloudemu:gcpBsPortName"
	bsHealthChecksTag    = "cloudemu:gcpBsHealthChecks"
	bsSchemeTag          = "cloudemu:gcpBsScheme"
	bsSessionAffinityTag = "cloudemu:gcpBsSessionAffinity"
	bsTimeoutSecTag      = "cloudemu:gcpBsTimeoutSec"
	bsCreationTag        = "cloudemu:gcpBsCreationTimestamp" // pre-CreatedTime snapshots only
	bsBackendsTag        = "cloudemu:gcpBsBackends"
	bsConnDrainTag       = "cloudemu:gcpBsConnectionDraining"
	bsCdnPolicyTag       = "cloudemu:gcpBsCdnPolicy"
	bsEnableCDNTag       = "cloudemu:gcpBsEnableCDN"
	bsNetworkTag         = "cloudemu:gcpBsNetwork"
	// bsNameTag/bsScopeTag carry the client-facing name and scope key so a
	// scope-prefixed driver record re-emits its real name at its real scope.
	bsNameTag  = "cloudemu:gcpBsName"
	bsScopeTag = "cloudemu:gcpBsScope"
)

// backendServiceTags folds the GCP-specific backend-service fields into a fresh
// tag map so they round-trip through the driver.
func backendServiceTags(req *backendServiceRequest) map[string]string {
	tags := map[string]string{}
	mergeBackendServiceTags(tags, req)

	return tags
}

// mergeBackendServiceTags sets a tag for each non-empty field of req, leaving
// tags for omitted fields untouched (patch-merge semantics).
func mergeBackendServiceTags(tags map[string]string, req *backendServiceRequest) {
	if req.Description != "" {
		tags[bsDescriptionTag] = req.Description
	}

	if req.PortName != "" {
		tags[bsPortNameTag] = req.PortName
	}

	if len(req.HealthChecks) > 0 {
		tags[bsHealthChecksTag] = strings.Join(req.HealthChecks, ",")
	}

	if req.LoadBalancingScheme != "" {
		tags[bsSchemeTag] = req.LoadBalancingScheme
	}

	if req.SessionAffinity != "" {
		tags[bsSessionAffinityTag] = req.SessionAffinity
	}

	if req.TimeoutSec != 0 {
		tags[bsTimeoutSecTag] = strconv.Itoa(req.TimeoutSec)
	}

	mergeBackendServiceCDNTags(tags, req)
}

// mergeBackendServiceCDNTags folds the nested backend-service fields
// (backends[], connectionDraining, cdnPolicy, enableCDN) into tags as JSON so
// they round-trip through the driver's flat tag map.
func mergeBackendServiceCDNTags(tags map[string]string, req *backendServiceRequest) {
	if len(req.Backends) > 0 {
		encodeJSONTag(tags, bsBackendsTag, req.Backends)
	}

	if req.ConnectionDraining != nil {
		encodeJSONTag(tags, bsConnDrainTag, req.ConnectionDraining)
	}

	if req.CdnPolicy != nil {
		// signedUrlKeyNames is output-only; the names live in bsSignedURLKeysTag.
		policy := *req.CdnPolicy
		policy.SignedURLKeyNames = nil
		encodeJSONTag(tags, bsCdnPolicyTag, &policy)
	}

	if req.EnableCDN != nil {
		tags[bsEnableCDNTag] = strconv.FormatBool(*req.EnableCDN)
	}
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) toForwardingRuleResponse(ctx context.Context, lb *lbdriver.LBInfo,
	rp gcprest.ResourcePath, host string,
) forwardingRuleResponse {
	name := displayName(lb.Tags, frNameTag, lb.Name)
	out := forwardingRuleResponse{
		Kind:                "compute#forwardingRule",
		ID:                  numericID(lb.ID),
		Name:                name,
		IPAddress:           forwardingRuleIP(lb),
		IPProtocol:          tagOrDefault(lb.Tags, frProtocolTag, "TCP"),
		PortRange:           lb.Tags[frPortRangeTag],
		Target:              lb.Tags[frTargetTag],
		Description:         lb.Tags[frDescriptionTag],
		LoadBalancingScheme: forwardingRuleScheme(lb),
		Network:             lb.Tags[frNetworkTag],
		Subnetwork:          lb.Tags[frSubnetworkTag],
		CreationTimestamp:   createdStamp(lb.CreatedTime, lb.Tags, frCreationTag),
		SelfLink:            gcprest.SelfLink(host, rp.Project, rp.Scope, rp.ScopeName, resourceForwardingRules, name),
	}

	h.applyPSCFields(ctx, &out, lb)
	applyForwardingRuleExtras(&out, lb, rp, host)

	// A linked listener (a rule referencing a backend service) supersedes the
	// round-tripped protocol/portRange and adds the backendService self-link.
	if listeners, err := h.lb.DescribeListeners(ctx, lb.ARN); err == nil && len(listeners) > 0 {
		out.IPProtocol = protocolOrDefault(listeners[0].Protocol)
		// An allPorts or ports[] rule has no portRange; never report "0".
		if listeners[0].Port > 0 && !usesPortList(lb.Tags) {
			out.PortRange = strconv.Itoa(listeners[0].Port)
		}

		if tgName := h.tgNameByARN(ctx, listeners[0].TargetGroupARN); tgName != "" {
			out.BackendService = gcprest.SelfLink(host, rp.Project, rp.Scope, rp.ScopeName,
				resourceBackendServices, tgName)
		}
	}

	return out
}

// tgNameByARN resolves a target-group ARN back to its client-facing name for
// response links.
func (h *Handler) tgNameByARN(ctx context.Context, arn string) string {
	if arn == "" {
		return ""
	}

	tgs, err := h.lb.DescribeTargetGroups(ctx, []string{arn})
	if err != nil || len(tgs) == 0 {
		return ""
	}

	return displayName(tgs[0].Tags, bsNameTag, tgs[0].Name)
}

// backendServiceName extracts the trailing backend-service name from a compute
// self-link or relative reference.
func backendServiceName(ref string) string {
	if ref == "" {
		return ""
	}

	const marker = "/backendServices/"

	if idx := strings.LastIndex(ref, marker); idx >= 0 {
		return ref[idx+len(marker):]
	}

	return ref
}

// backendServiceInUse returns the name of a resource still referencing the
// backend service, or "" when it is safe to delete. A forwarding rule (via its
// linked listener) or a url-map (defaultService / pathMatchers) both pin it.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) backendServiceInUse(ctx context.Context, rp gcprest.ResourcePath, bsName, tgARN string) string {
	if fr := h.forwardingRuleRefTG(ctx, tgARN); fr != "" {
		return fr
	}

	proxies := []string{resourceTargetTCPProxies, resourceTargetSSLProxies}
	proxyPath := rp
	proxyPath.ResourceName = bsName

	if proxy := h.opaqueRefsField(ctx, proxyPath, proxies, fieldService); proxy != "" {
		return proxy
	}

	return h.urlMapRefBackendService(ctx, rp, bsName)
}

// forwardingRuleRefTG returns the name of a forwarding rule whose listener
// targets tgARN, or "" when none does.
func (h *Handler) forwardingRuleRefTG(ctx context.Context, tgARN string) string {
	lbs, err := h.lb.DescribeLoadBalancers(ctx, nil)
	if err != nil {
		return ""
	}

	for i := range lbs {
		listeners, lerr := h.lb.DescribeListeners(ctx, lbs[i].ARN)
		if lerr != nil {
			continue
		}

		for j := range listeners {
			if listeners[j].TargetGroupARN == tgARN {
				return displayName(lbs[i].Tags, frNameTag, lbs[i].Name)
			}
		}
	}

	return ""
}

// urlMapRefBackendService returns the name of a same-scope url-map referencing
// bsName (as defaultService or in a pathMatcher), or "" when none does.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) urlMapRefBackendService(ctx context.Context, rp gcprest.ResourcePath, bsName string) string {
	store, ok := h.gcpStore()
	if !ok {
		return ""
	}

	maps, err := store.ListGCPResources(ctx, resourceURLMaps, scopeKeyOf(rp))
	if err != nil {
		return ""
	}

	for i := range maps {
		if bodyRefsBackendService(maps[i].Body, bsName, rp.Project) {
			return maps[i].Name
		}
	}

	return ""
}

// bodyRefsBackendService walks an opaque url-map body for any "service" /
// "defaultService" member whose reference resolves to bsName in project.
func bodyRefsBackendService(v any, bsName, project string) bool {
	switch t := v.(type) {
	case map[string]any:
		return mapRefsBackendService(t, bsName, project)
	case []any:
		for i := range t {
			if bodyRefsBackendService(t[i], bsName, project) {
				return true
			}
		}
	}

	return false
}

// mapRefsBackendService checks one map node for a backend-service reference and
// recurses into its members.
func mapRefsBackendService(m map[string]any, bsName, project string) bool {
	for k, val := range m {
		// backendService is the member of weightedBackendServices and
		// requestMirrorPolicy.
		if k == fieldService || k == fieldDefaultService || k == "backendService" {
			if s, ok := val.(string); ok && backendServiceName(s) == bsName && refInProject(s, project) {
				return true
			}
		}

		if bodyRefsBackendService(val, bsName, project) {
			return true
		}
	}

	return false
}

// validateHealthCheckRefs rejects a create/patch whose healthChecks[] names a
// health check that does not exist, matching real GCP's "Invalid value for
// field 'resource.healthChecks[N]'" rejection. Each ref is resolved in the scope
// it names: a regional backend service may use a global health check only for
// the schemes globalHCAllowed accepts. It is a no-op when the driver has no
// GCP resource store, so non-GCP drivers stay unaffected.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) validateHealthCheckRefs(ctx context.Context, rp gcprest.ResourcePath, scheme string, refs []string) error {
	if len(refs) == 0 {
		return nil
	}

	store, ok := h.gcpStore()
	if !ok {
		return nil
	}

	own := scopeKeyOf(rp)

	for i, ref := range refs {
		scope := hcRefScope(ref, own)
		if err := checkHealthCheckScope(i, ref, own, scope, scheme); err != nil {
			return err
		}

		err := errOtherProject
		if refInProject(ref, rp.Project) {
			_, err = store.GetGCPResource(ctx, resourceHealthChecks, scope, lastPathSegment(ref))
		}

		if err == nil {
			continue
		}

		if cerrors.IsNotFound(err) {
			return cerrors.Newf(cerrors.InvalidArgument,
				"Invalid value for field 'resource.healthChecks[%d]': '%s'. The referenced health check resource cannot be found.", i, ref)
		}

		return err
	}

	return nil
}

// globalHCAllowed reports whether a regional backend service with scheme may
// use a global health check. Only the internal passthrough NLB (INTERNAL) can;
// every other regional load balancer requires a regional one.
func globalHCAllowed(scheme string) bool {
	return scheme == schemeInternal
}

// schemeInternal is the default scheme of a regional backend service.
const schemeInternal = "INTERNAL"

// checkHealthCheckScope enforces the health-check scope rules for the i-th ref:
// a global backend service uses global checks only, and a regional one uses
// checks in its own region, or global ones when globalHCAllowed. A
// regional backend service with no scheme is INTERNAL, the API default.
func checkHealthCheckScope(i int, ref, own, scope, scheme string) error {
	if scope == own {
		return nil
	}

	if own != gcprest.ScopeGlobal && scope == gcprest.ScopeGlobal {
		if scheme == "" {
			scheme = schemeInternal
		}

		if globalHCAllowed(scheme) {
			return nil
		}

		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid value for field 'resource.healthChecks[%d]': '%s'. "+
				"A regional backend service with load balancing scheme %s must use a regional health check.", i, ref, scheme)
	}

	return cerrors.Newf(cerrors.InvalidArgument,
		"Invalid value for field 'resource.healthChecks[%d]': '%s'. "+
			"The health check must be in the same scope as the backend service.", i, ref)
}

// hcRefScope returns the scope a health-check reference names: "global" for a
// .../global/healthChecks/x ref, the region for .../regions/{r}/healthChecks/x,
// and ownScope for a bare name. It accepts full URLs and the relative
// projects/p/... form Terraform uses as a resource id.
func hcRefScope(ref, ownScope string) string {
	parts := strings.Split(ref, "/")

	for i := 1; i < len(parts); i++ {
		if parts[i] != resourceHealthChecks {
			continue
		}

		if parts[i-1] == gcprest.ScopeGlobal {
			return gcprest.ScopeGlobal
		}

		if i >= 2 && parts[i-2] == gcprest.ScopeRegions {
			return parts[i-1]
		}
	}

	return ownScope
}

// storedBSScheme returns reqScheme, or the stored scheme of the backend service
// being patched when the request omits it.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) storedBSScheme(ctx context.Context, rp gcprest.ResourcePath, reqScheme string) string {
	if reqScheme != "" {
		return reqScheme
	}

	if tg, err := h.findTGByName(ctx, rp, rp.ResourceName); err == nil {
		return tg.Tags[bsSchemeTag]
	}

	return ""
}

// firstPort parses the low end of a GCP portRange (e.g. "80" or "80-80").
func firstPort(portRange string) int {
	if portRange == "" {
		return 0
	}

	if idx := strings.Index(portRange, "-"); idx >= 0 {
		portRange = portRange[:idx]
	}

	n, err := strconv.Atoi(strings.TrimSpace(portRange))
	if err != nil {
		return 0
	}

	return n
}

// driverSchemeInternal is the driver-side scheme value for internal LBs.
const driverSchemeInternal = "internal"

// schemeFromRule maps a GCP loadBalancingScheme to the driver scheme.
func schemeFromRule(req *forwardingRuleRequest) string {
	if strings.EqualFold(req.LoadBalancingScheme, "INTERNAL") {
		return driverSchemeInternal
	}

	return "internet-facing"
}

// schemeToGCP maps the driver scheme back to a GCP loadBalancingScheme.
func schemeToGCP(scheme string) string {
	if scheme == driverSchemeInternal {
		return "INTERNAL"
	}

	return "EXTERNAL"
}

// protocolOrDefault normalizes a stored listener protocol, defaulting to TCP.
func protocolOrDefault(p string) string {
	if p == "" {
		return "TCP"
	}

	return p
}

// fnvHash is a 64-bit FNV-1a hash used to derive stable synthetic identity
// (numeric IDs, fingerprints, IP addresses) from a resource's name/ID.
func fnvHash(s string) uint64 {
	const fnvOffset uint64 = 14695981039346656037

	const fnvPrime uint64 = 1099511628211

	h := fnvOffset
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= fnvPrime
	}

	return h
}

// numericID returns a stable uint64-shaped string derived from a driver ID.
// GCP wire IDs are uint64 and proto JSON unmarshalling rejects anything else.
// The value is kept within int64 as well: Terraform's google provider reads
// every compute id into an int (e.g. forwarding_rule_id), and a full-range
// uint64 fails that read with "expected type 'int', got unconvertible type
// 'string'". Real GCP ids never set the top bit.
func numericID(driverID string) string {
	return strconv.FormatUint(positiveID(fnvHash(driverID)), 10)
}

// positiveID masks a hash to a non-zero 63-bit value, so a synthetic numeric
// id fits both uint64 (the proto type) and int64 (the Terraform schema type).
func positiveID(h uint64) uint64 {
	n := h & math.MaxInt64
	if n == 0 {
		n = 1
	}

	return n
}

// fingerprintOf returns a stable base64 fingerprint for a resource. GCP returns
// a fingerprint on every resource and requires it on patch; a stable value is
// enough for a read-modify-write client since the mock does not enforce it.
func fingerprintOf(name string) string {
	var b [8]byte

	binary.BigEndian.PutUint64(b[:], fnvHash("fp:"+name))

	return base64.StdEncoding.EncodeToString(b[:])
}

// Reserved tag keys carry the GCP forwarding-rule fields the driver's load
// balancer can't model.
const (
	frPortRangeTag   = "cloudemu:gcpFrPortRange"
	frProtocolTag    = "cloudemu:gcpFrIPProtocol"
	frSchemeTag      = providerlb.RuleSchemeTag
	frIPAddressTag   = providerlb.RuleIPAddressTag
	frDescriptionTag = "cloudemu:gcpFrDescription"
	frCreationTag    = "cloudemu:gcpFrCreationTimestamp" // pre-CreatedTime snapshots only
	frTargetTag      = "cloudemu:gcpFrTarget"
	frNetworkTag     = "cloudemu:gcpFrNetwork"
	frSubnetworkTag  = providerlb.RuleSubnetworkTag
	// frNameTag/frScopeTag carry the client-facing name and scope key so a
	// scope-prefixed driver record re-emits its real name at its real scope.
	frNameTag  = providerlb.RuleNameTag
	frScopeTag = providerlb.RuleScopeTag
	// frProjectTag carries the project that owns the rule, read by the
	// provider when it leases the rule's subnet IP.
	frProjectTag = providerlb.RuleProjectTag
)

// createdStamp is the provider's creation time in RFC3339. A record from an
// older snapshot carries it in legacyTag instead.
func createdStamp(t time.Time, tags map[string]string, legacyTag string) string {
	if t.IsZero() {
		return tags[legacyTag]
	}

	return t.UTC().Format(time.RFC3339)
}

// forwardingRuleTags folds the GCP-specific forwarding-rule fields into a tag
// map so they round-trip through the driver's LB record.
func forwardingRuleTags(req *forwardingRuleRequest) map[string]string {
	tags := map[string]string{}

	if req.PortRange != "" {
		tags[frPortRangeTag] = req.PortRange
	}

	if req.IPProtocol != "" {
		tags[frProtocolTag] = req.IPProtocol
	}

	if req.Target != "" {
		tags[frTargetTag] = req.Target
	}

	if req.LoadBalancingScheme != "" {
		tags[frSchemeTag] = req.LoadBalancingScheme
	}

	if req.IPAddress != "" {
		tags[frIPAddressTag] = req.IPAddress
	}

	if req.Description != "" {
		tags[frDescriptionTag] = req.Description
	}

	if req.Network != "" {
		tags[frNetworkTag] = req.Network
	}

	if req.Subnetwork != "" {
		tags[frSubnetworkTag] = req.Subnetwork
	}

	mergeForwardingRuleExtraTags(tags, req)

	return tags
}

// forwardingRuleIP returns the rule's IP address: the client-supplied one when
// present, otherwise a stable synthetic IPv4 (real GCP returns an IP, never a
// hostname).
func forwardingRuleIP(lb *lbdriver.LBInfo) string {
	if ip := lb.Tags[frIPAddressTag]; ip != "" {
		return ip
	}

	if isPSCTarget(lb.Tags[frTargetTag]) || isInternalScheme(lb.Tags[frSchemeTag]) {
		return pscInternalIP(lb)
	}

	// Derive a deterministic public-looking IPv4 from the LB identity.
	h := fnvHash("ip:" + lb.ID + lb.Name)

	const octetMod = 254

	o2 := byte(h%octetMod) + 1
	o3 := byte((h>>8)%octetMod) + 1
	o4 := byte((h>>16)%octetMod) + 1

	return "34." + strconv.Itoa(int(o2)) + "." + strconv.Itoa(int(o3)) + "." + strconv.Itoa(int(o4))
}

// forwardingRuleScheme returns the exact GCP loadBalancingScheme, preferring the
// round-tripped value (EXTERNAL_MANAGED / INTERNAL_MANAGED / …) over the driver
// scheme's lossy EXTERNAL/INTERNAL collapse. A Private Service Connect
// consumer rule sent without a scheme has none, so no default is synthesized.
func forwardingRuleScheme(lb *lbdriver.LBInfo) string {
	if s := lb.Tags[frSchemeTag]; s != "" {
		return s
	}

	if isPSCTarget(lb.Tags[frTargetTag]) {
		return ""
	}

	return schemeToGCP(lb.Scheme)
}

// tagOrDefault returns tags[key], or def when absent/empty.
func tagOrDefault(tags map[string]string, key, def string) string {
	if v := tags[key]; v != "" {
		return v
	}

	return def
}

// conflictIfExists writes a 409 alreadyExists (or the underlying error) and
// returns true when a name-existence probe found the resource or errored; it
// returns false, letting the caller proceed, only when findErr is NotFound.
func conflictIfExists(w http.ResponseWriter, findErr error, msg string) bool {
	switch {
	case findErr == nil:
		gcprest.WriteError(w, http.StatusConflict, "alreadyExists", msg)
		return true
	case !cerrors.IsNotFound(findErr):
		gcprest.WriteCErr(w, findErr)
		return true
	default:
		return false
	}
}

func hostOf(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}

	return scheme + "://" + r.Host
}
