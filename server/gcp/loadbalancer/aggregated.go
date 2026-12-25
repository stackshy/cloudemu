package loadbalancer

// aggregatedList for the load-balancing collections: every scope's resources,
// grouped under "global", "regions/{r}" or "zones/{z}".

import (
	"context"
	"net/http"
	"regexp"

	"github.com/stackshy/cloudemu/v2/server/wire/gcplist"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

var zoneScope = regexp.MustCompile(`-(?:[a-z]|ai[0-9]+[a-z])$`)

// aggregatedKinds maps a collection with an aggregatedList method to its list
// kind.
func aggregatedKinds() map[string]string {
	return map[string]string{
		resourceForwardingRules:    "compute#forwardingRuleAggregatedList",
		resourceBackendServices:    "compute#backendServiceAggregatedList",
		resourceHealthChecks:       "compute#healthChecksAggregatedList",
		resourceURLMaps:            "compute#urlMapsAggregatedList",
		resourceTargetHTTPProxies:  "compute#targetHttpProxyAggregatedList",
		resourceTargetHTTPSProxies: "compute#targetHttpsProxyAggregatedList",
		resourceTargetTCPProxies:   "compute#targetTcpProxyAggregatedList",
		resourceTargetPools:        "compute#targetPoolAggregatedList",
		resourceTargetInstances:    "compute#targetInstanceAggregatedList",
		resourceSslCertificates:    "compute#sslCertificateAggregatedList",
		resourceSslPolicies:        "compute#sslPoliciesAggregatedList",
		resourceSecurityPolicies:   "compute#securityPoliciesAggregatedList",
		resourceNEGs:               "compute#networkEndpointGroupAggregatedList",
		resourceInstanceGroups:     "compute#instanceGroupAggregatedList",
	}
}

func scopeSegment(scope string) string {
	switch {
	case scope == gcprest.ScopeGlobal:
		return scope
	case zoneScope.MatchString(scope):
		return gcprest.ScopeZones + "/" + scope
	}

	return gcprest.ScopeRegions + "/" + scope
}

// scopedPath is the resource path of one scope's records.
func scopedPath(project, scope, collection string) gcprest.ResourcePath {
	rp := gcprest.ResourcePath{Project: project, Scope: gcprest.ScopeGlobal, ResourceType: collection}

	switch {
	case scope == gcprest.ScopeGlobal:
	case zoneScope.MatchString(scope):
		rp.Scope, rp.ScopeName = gcprest.ScopeZones, scope
	default:
		rp.Scope, rp.ScopeName = gcprest.ScopeRegions, scope
	}

	return rp
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) serveAggregated(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if r.Method != http.MethodGet || rp.ResourceName != "" {
		writeUnknownVerb(w, r)
		return
	}

	items, err := h.aggregatedItems(r.Context(), rp, hostOf(r))
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	grouped, next, ok := gcplist.AggregatedPage(w, r, items, nameOfItem)
	if !ok {
		return
	}

	out := make(map[string]any, len(grouped))
	for scope, list := range grouped {
		out[scope] = map[string]any{rp.ResourceType: list}
	}

	resp := map[string]any{
		fieldKind:     aggregatedKinds()[rp.ResourceType],
		fieldID:       "projects/" + rp.Project + "/aggregated/" + rp.ResourceType,
		fieldItems:    out,
		fieldSelfLink: hostOf(r) + gcprest.BasePrefix + "projects/" + rp.Project + "/aggregated/" + rp.ResourceType,
	}
	if next != "" {
		resp["nextPageToken"] = next
	}

	gcprest.WriteJSON(w, http.StatusOK, resp)
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) aggregatedItems(ctx context.Context, rp gcprest.ResourcePath, host string,
) ([]gcplist.Scoped[map[string]any], error) {
	switch rp.ResourceType {
	case resourceForwardingRules:
		return h.aggregatedForwardingRules(ctx, rp.Project, host)
	case resourceBackendServices:
		return h.aggregatedBackendServices(ctx, rp.Project, host)
	}

	store, ok := h.gcpStore()
	if !ok {
		return nil, nil
	}

	collections := []string{rp.ResourceType}
	if rp.ResourceType == resourceInstanceGroups {
		collections = append(collections, resourceRegionInstanceGroups)
	}

	var out []gcplist.Scoped[map[string]any]

	for _, coll := range collections {
		list, err := store.ListGCPResources(ctx, coll, "")
		if err != nil {
			return nil, err
		}

		for i := range list {
			path := scopedPath(rp.Project, list[i].Scope, coll)
			out = append(out, gcplist.Scoped[map[string]any]{
				Scope: scopeSegment(list[i].Scope), Item: gcpResourceJSON(&list[i], path, host),
			})
		}
	}

	if rp.ResourceType == resourceInstanceGroups {
		out = append(out, h.aggregatedManagedInstanceGroupItems(rp.Project, host)...)
	}

	return out, nil
}

func (h *Handler) aggregatedForwardingRules(ctx context.Context, project, host string,
) ([]gcplist.Scoped[map[string]any], error) {
	lbs, err := h.lb.DescribeLoadBalancers(ctx, nil)
	if err != nil {
		return nil, err
	}

	out := make([]gcplist.Scoped[map[string]any], 0, len(lbs))

	for i := range lbs {
		scope := lbs[i].Tags[frScopeTag]
		if scope == "" {
			scope = gcprest.ScopeGlobal
		}

		item, err := toMap(h.toForwardingRuleResponse(ctx, &lbs[i], scopedPath(project, scope, resourceForwardingRules), host))
		if err != nil {
			return nil, err
		}

		out = append(out, gcplist.Scoped[map[string]any]{Scope: scopeSegment(scope), Item: item})
	}

	return out, nil
}

func (h *Handler) aggregatedBackendServices(ctx context.Context, project, host string,
) ([]gcplist.Scoped[map[string]any], error) {
	tgs, err := h.lb.DescribeTargetGroups(ctx, nil)
	if err != nil {
		return nil, err
	}

	out := make([]gcplist.Scoped[map[string]any], 0, len(tgs))

	for i := range tgs {
		scope := tgs[i].Tags[bsScopeTag]
		if scope == "" {
			scope = gcprest.ScopeGlobal
		}

		path := scopedPath(project, scope, resourceBackendServices)
		out = append(out, gcplist.Scoped[map[string]any]{
			Scope: scopeSegment(scope), Item: backendServiceJSON(&tgs[i], path, host),
		})
	}

	return out, nil
}
