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

	if err := h.gce.CheckNewGCPBackendService(r.Context(), scopeKeyOf(rp), req.Name, backendServiceRefs(&req)); err != nil {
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

	gcprest.WriteComputeOperation(w, r, hostOf(r))
}

// backendServiceRefs are the resources a backend service request names.
func backendServiceRefs(req *backendServiceRequest) *lbdriver.GCPBackendServiceRefs {
	refs := &lbdriver.GCPBackendServiceRefs{
		Scheme: req.LoadBalancingScheme, HealthChecks: req.HealthChecks, Backends: make([]lbdriver.GCPBackendRef, len(req.Backends)),
	}

	for i := range req.Backends {
		refs.Backends[i] = lbdriver.GCPBackendRef{Group: req.Backends[i].Group, BalancingMode: req.Backends[i].BalancingMode}
	}

	return refs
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
		gcprest.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "load balancer driver cannot patch backend services"))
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

	err := h.gce.CheckGCPBackendServicePatch(r.Context(), scopeKeyOf(rp), rp.ResourceName, backendServiceRefs(&req))
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	stale := false

	err = patcher.PatchGCPBackendService(r.Context(), scopedDriverName(rp, rp.ResourceName), func(tg *lbdriver.TargetGroupInfo) {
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

	gcprest.WriteComputeOperation(w, r, hostOf(r))
}

// applyBackendServicePatch merges req onto tg and bumps its generation. It
// reports true, leaving tg untouched, when req carries a stale fingerprint.
func applyBackendServicePatch(tg *lbdriver.TargetGroupInfo, req *backendServiceRequest, raw map[string]any) bool {
	if req.Fingerprint != "" && !lbdriver.SameGCPFingerprint(req.Fingerprint, generationFingerprint(tg.Name, tg.Tags, bsGenerationTag)) {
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
	lbdriver.BumpGCPGeneration(tg.Tags, bsGenerationTag)

	return false
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) getBackendService(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	tg, err := h.gce.FindGCPBackendService(r.Context(), scopeKeyOf(rp), rp.ResourceName)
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
	if _, err := h.gce.FindGCPBackendService(r.Context(), scopeKeyOf(rp), rp.ResourceName); err != nil {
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

	collection, location, name := lbdriver.ParseGCPGroupRef(group)
	if collection == "" || collection == resourceNEGs || !refInProject(group, scope.ProjectOr(ctx, "")) {
		return nil
	}

	res, err := store.GetGCPResource(ctx, collection, location, name)
	if err != nil {
		return nil
	}

	return sortedMembers(membersOf(res.Body))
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
	tg, err := h.gce.FindGCPBackendService(r.Context(), scopeKeyOf(rp), rp.ResourceName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if err := h.gce.CheckGCPUnused(r.Context(), rp.ResourceType, scopeKeyOf(rp), rp.ResourceName); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if err := h.lb.DeleteTargetGroup(r.Context(), tg.ARN); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcpiam.DeletePolicies(r.Context(), h.iam, gcpiam.ComputeName(rp))

	gcprest.WriteComputeOperation(w, r, hostOf(r))
}

// --- forwarding rules (load balancers) ---

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) insertForwardingRule(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	var req forwardingRuleRequest

	if _, ok := h.decodeWithRaw(w, r, resourceForwardingRules, true, &req); !ok {
		return
	}

	if err := h.gce.CheckNewGCPForwardingRule(r.Context(), scopeKeyOf(rp), req.Name, forwardingRuleRefs(&req)); err != nil {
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
			if gone := h.gce.CheckGCPRuleAttachment(r.Context(), scopeKeyOf(rp), req.Target); gone != nil {
				err = gone
			}
		}

		gcprest.WriteCErr(w, err)

		return
	}

	if err := h.linkForwardingRuleBackend(r.Context(), rp, &req, lb.ARN); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteComputeOperation(w, r, hostOf(r))
}

func forwardingRuleRefs(req *forwardingRuleRequest) *lbdriver.GCPForwardingRuleRefs {
	return &lbdriver.GCPForwardingRuleRefs{
		Scheme: req.LoadBalancingScheme, Network: req.Network, Target: req.Target, PortRange: req.PortRange,
		AllPorts: req.AllPorts != nil && *req.AllPorts, Ports: len(req.Ports),
	}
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
	if req.BackendService == "" {
		return nil
	}

	tg, err := h.gce.CheckRuleBackendGCP(ctx, scopeKeyOf(rp), req.BackendService)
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

// scopedDriverName is the name the driver has a rule or backend service under.
//
//nolint:gocritic // rp is a request-scoped value
func scopedDriverName(rp gcprest.ResourcePath, name string) string {
	return lbdriver.GCPScopedName(scopeKeyOf(rp), name)
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) getForwardingRule(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	lb, err := h.gce.FindGCPForwardingRule(r.Context(), scopeKeyOf(rp), rp.ResourceName)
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
	lb, err := h.gce.FindGCPForwardingRule(r.Context(), scopeKeyOf(rp), rp.ResourceName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if err := h.lb.DeleteLoadBalancer(r.Context(), lb.ARN); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	h.disconnectPSCEndpoint(r.Context(), lb)

	gcprest.WriteComputeOperation(w, r, hostOf(r))
}

// --- lookups + response shaping ---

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
	resp.CreationTimestamp = createdStamp(tg.CreatedTime)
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
	bsHealthChecksTag    = lbdriver.GCPServiceHealthChecksTag
	bsSchemeTag          = lbdriver.GCPServiceSchemeTag
	bsSessionAffinityTag = "cloudemu:gcpBsSessionAffinity"
	bsTimeoutSecTag      = "cloudemu:gcpBsTimeoutSec"
	bsBackendsTag        = lbdriver.GCPServiceBackendsTag
	bsConnDrainTag       = "cloudemu:gcpBsConnectionDraining"
	bsCdnPolicyTag       = "cloudemu:gcpBsCdnPolicy"
	bsEnableCDNTag       = "cloudemu:gcpBsEnableCDN"
	bsNetworkTag         = "cloudemu:gcpBsNetwork"
	// bsNameTag/bsScopeTag carry the client-facing name and scope key so a
	// scope-prefixed driver record re-emits its real name at its real scope.
	bsNameTag  = lbdriver.GCPServiceNameTag
	bsScopeTag = lbdriver.GCPServiceScopeTag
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
		CreationTimestamp:   createdStamp(lb.CreatedTime),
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
	frPortRangeTag   = lbdriver.GCPRulePortRangeTag
	frProtocolTag    = lbdriver.GCPRuleProtocolTag
	frSchemeTag      = lbdriver.GCPRuleSchemeTag
	frIPAddressTag   = lbdriver.GCPRuleIPAddressTag
	frDescriptionTag = "cloudemu:gcpFrDescription"
	frTargetTag      = lbdriver.GCPRuleTargetTag
	frNetworkTag     = "cloudemu:gcpFrNetwork"
	frSubnetworkTag  = lbdriver.GCPRuleSubnetworkTag
	// frNameTag/frScopeTag carry the client-facing name and scope key so a
	// scope-prefixed driver record re-emits its real name at its real scope.
	frNameTag  = lbdriver.GCPRuleNameTag
	frScopeTag = lbdriver.GCPRuleScopeTag
	// frProjectTag carries the project that owns the rule, read by the
	// provider when it leases the rule's subnet IP.
	frProjectTag = lbdriver.GCPRuleProjectTag
)

// createdStamp is the provider's creation time in RFC3339.
func createdStamp(t time.Time) string {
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

func hostOf(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}

	return scheme + "://" + r.Host
}
