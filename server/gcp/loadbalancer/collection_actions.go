package loadbalancer

// Sub-resource verbs on the opaque compute resources: target proxy setters,
// security policy rules, network endpoint group membership, target pool edits
// and urlMaps.validate.

import (
	"net/http"
	"slices"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

// L7 front-end, security and endpoint collections served through the opaque
// store.
const (
	resourceNEGs              = lbdriver.GCPNetworkEndpointGroupCollection
	resourceSecurityPolicies  = "securityPolicies"
	resourceSslPolicies       = "sslPolicies"
	resourceTargetTCPProxies  = "targetTcpProxies"
	resourceTargetSSLProxies  = "targetSslProxies"
	resourceTargetGRPCProxies = "targetGrpcProxies"
	resourceTargetInstances   = "targetInstances"
	resourceHTTPHealthChecks  = "httpHealthChecks"
	resourceHTTPSHealthChecks = "httpsHealthChecks"
)

const (
	actionSetSslPolicy      = "setSslPolicy"
	actionSetBackendService = "setBackendService"
	actionSetProxyHeader    = "setProxyHeader"
	actionSetCertificateMap = "setCertificateMap"
	actionSetQuicOverride   = "setQuicOverride"
	actionValidate          = "validate"
	actionSetTarget         = "setTarget"

	nameListAvailableFeatures = "listAvailableFeatures"

	actionAddRule           = "addRule"
	actionPatchRule         = "patchRule"
	actionRemoveRule        = "removeRule"
	actionAddHealthCheck    = "addHealthCheck"
	actionRemoveHealthCheck = "removeHealthCheck"

	fieldItems         = "items"
	fieldLoadSucceeded = "loadSucceeded"
	fieldTestPassed    = "testPassed"
	actionAddInstance  = "addInstance"
	actionSetBackup    = "setBackup"
	healthStateHealthy = "HEALTHY"

	fieldSslPolicy = "sslPolicy"
	fieldInstances = "instances"
)

// proxySetter is the body member a proxy set* verb writes and the collections
// that have the verb.
type proxySetter struct {
	field       string
	collections []string
}

func proxySetters() map[string]proxySetter {
	https := resourceTargetHTTPSProxies
	ssl := resourceTargetSSLProxies

	return map[string]proxySetter{
		actionSetURLMap:          {fieldURLMap, []string{resourceTargetHTTPProxies, https}},
		actionSetSslCertificates: {fieldSslCertificates, []string{https, ssl}},
		actionSetSslPolicy:       {fieldSslPolicy, []string{https, ssl}},
		actionSetCertificateMap:  {"certificateMap", []string{https, ssl}},
		actionSetQuicOverride:    {"quicOverride", []string{https}},
		actionSetBackendService:  {fieldService, []string{resourceTargetTCPProxies, ssl}},
		actionSetProxyHeader:     {"proxyHeader", []string{resourceTargetTCPProxies, ssl}},
	}
}

// routeResourceAction serves {collection}/{name}/{verb}. A verb the collection
// does not have is a 404 rather than the parent resource.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) routeResourceAction(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if setter, ok := proxySetters()[rp.Action]; ok && slices.Contains(setter.collections, rp.ResourceType) {
		if r.Method == http.MethodPost {
			h.setProxyField(w, r, rp, setter.field)
			return
		}
	}

	var handled bool

	switch rp.ResourceType {
	case resourceURLMaps:
		handled = h.urlMapAction(w, r, rp)
	case resourceSecurityPolicies:
		handled = h.securityPolicyAction(w, r, rp)
	case resourceNEGs:
		handled = h.endpointGroupAction(w, r, rp)
	case resourceTargetPools:
		handled = h.targetPoolAction(w, r, rp)
	case resourceInstanceGroups, resourceRegionInstanceGroups:
		handled = h.instanceGroupAction(w, r, rp)
	}

	if !handled {
		writeUnknownVerb(w, r)
	}
}

func writeUnknownVerb(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		gcprest.WriteCErr(w, cerrors.New(cerrors.NotFound, "The requested URL was not found: "+r.URL.Path))
		return
	}

	gcprest.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, gcprest.ReasonMethodNotAllowed, "method not allowed"))
}

// setProxyField applies a target proxy set* verb: the reference is checked and
// then stored on the proxy, or removed when the body leaves it empty.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) setProxyField(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath, field string) {
	body := map[string]any{}
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	value := body[field]
	if err := h.gce.CheckGCPReferences(r.Context(), rp.ResourceType, scopeKeyOf(rp), map[string]any{field: value}); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	h.editGCPResource(w, r, rp, func(res *lbdriver.GCPResource) {
		if res.Body == nil {
			res.Body = map[string]any{}
		}

		if isEmptyValue(value) {
			delete(res.Body, field)
		} else {
			res.Body[field] = value
		}
	})
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) urlMapAction(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) bool {
	switch {
	case r.Method == http.MethodPost && rp.Action == actionInvalidateCache:
		h.invalidateURLMapCache(w, r, rp)
	case r.Method == http.MethodPost && rp.Action == actionValidate:
		h.validateURLMap(w, r, rp)
	default:
		return false
	}

	return true
}

// validateURLMap answers urlMaps.validate with the load result of the URL map
// in the request body.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) validateURLMap(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	var req struct {
		Resource map[string]any `json:"resource"`
	}

	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	result := map[string]any{fieldLoadSucceeded: true, fieldTestPassed: true}
	if err := h.gce.CheckGCPReferences(r.Context(), resourceURLMaps, scopeKeyOf(rp), req.Resource); err != nil {
		result = map[string]any{fieldLoadSucceeded: false, fieldTestPassed: false, "loadErrors": []string{err.Error()}}
	}

	gcprest.WriteJSON(w, http.StatusOK, map[string]any{"result": result})
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) securityPolicyAction(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) bool {
	store, ok := h.lb.(lbdriver.GCPSecurityPolicyRules)
	if !ok || !isRuleVerb(r.Method, rp.Action) {
		return false
	}

	priority, err := strconv.Atoi(r.URL.Query().Get("priority"))
	if err != nil && rp.Action != actionAddRule {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "Invalid value for field 'priority'."))
		return true
	}

	if r.Method == http.MethodPost {
		h.editSecurityRule(w, r, rp, store, priority)
		return true
	}

	rule, err := store.GetGCPSecurityPolicyRule(r.Context(), scopeKeyOf(rp), rp.ResourceName, priority)
	if err != nil {
		gcprest.WriteCErr(w, err)
	} else {
		gcprest.WriteJSON(w, http.StatusOK, rule)
	}

	return true
}

func isRuleVerb(method, action string) bool {
	switch action {
	case "getRule":
		return method == http.MethodGet
	case actionAddRule, actionPatchRule, actionRemoveRule:
		return method == http.MethodPost
	}

	return false
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) editSecurityRule(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath,
	store lbdriver.GCPSecurityPolicyRules, priority int,
) {
	rule := map[string]any{}
	if rp.Action != actionRemoveRule && !gcprest.DecodeJSON(w, r, &rule) {
		return
	}

	var err error

	ctx, scope := r.Context(), scopeKeyOf(rp)

	switch rp.Action {
	case actionAddRule:
		err = store.AddGCPSecurityPolicyRule(ctx, scope, rp.ResourceName, rule)
	case actionPatchRule:
		err = store.PatchGCPSecurityPolicyRule(ctx, scope, rp.ResourceName, priority, rule)
	default:
		err = store.RemoveGCPSecurityPolicyRule(ctx, scope, rp.ResourceName, priority)
	}

	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteComputeOperation(w, r, hostOf(r))
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) endpointGroupAction(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) bool {
	store, ok := h.lb.(lbdriver.GCPNetworkEndpointStore)
	if !ok || r.Method != http.MethodPost {
		return false
	}

	var req struct {
		NetworkEndpoints []map[string]any `json:"networkEndpoints"`
	}

	ctx, scope := r.Context(), scopeKeyOf(rp)
	edit := store.AttachGCPNetworkEndpoints

	switch rp.Action {
	case "listNetworkEndpoints":
		h.listNetworkEndpoints(w, r, rp, store)
		return true
	case "attachNetworkEndpoints":
	case "detachNetworkEndpoints":
		edit = store.DetachGCPNetworkEndpoints
	default:
		return false
	}

	if !gcprest.DecodeJSON(w, r, &req) {
		return true
	}

	if err := edit(ctx, scope, rp.ResourceName, req.NetworkEndpoints); err != nil {
		gcprest.WriteCErr(w, err)
		return true
	}

	gcprest.WriteComputeOperation(w, r, hostOf(r))

	return true
}

//nolint:gocritic // rp is a request-scoped value
func (*Handler) listNetworkEndpoints(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath,
	store lbdriver.GCPNetworkEndpointStore,
) {
	endpoints, err := store.ListGCPNetworkEndpoints(r.Context(), scopeKeyOf(rp), rp.ResourceName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	items := make([]map[string]any, 0, len(endpoints))
	for _, e := range endpoints {
		items = append(items, map[string]any{"networkEndpoint": e})
	}

	gcprest.WriteJSON(w, http.StatusOK, map[string]any{
		fieldKind:  "compute#networkEndpointGroupsListNetworkEndpoints",
		fieldID:    "projects/" + rp.Project + "/" + listScopeSegment(rp) + "/" + resourceNEGs + "/" + rp.ResourceName,
		fieldItems: items,
	})
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) instanceGroupAction(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) bool {
	if r.Method != http.MethodPost {
		return false
	}

	switch rp.Action {
	case actionAddInstances:
		h.mutateInstanceGroupMembers(w, r, rp, true)
	case actionRemoveInstances:
		h.mutateInstanceGroupMembers(w, r, rp, false)
	case actionListInstances:
		h.listInstanceGroupInstances(w, r, rp)
	default:
		return false
	}

	return true
}
