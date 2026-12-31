package loadbalancer

// A resource that another one uses cannot be deleted, 400
// resourceInUseByAnotherResource.

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

// reasonResourceInUse is the reason of a refused delete.
const reasonResourceInUse = "resourceInUseByAnotherResource"

// CheckGCPUnused implements driver.GCPLoadBalancingChecks.
func (m *Mock) CheckGCPUnused(ctx context.Context, collection, scope, name string) error {
	rp := m.placeOf(ctx, collection, scope, name)
	user := ""

	switch collection {
	case collBackendServices:
		tg, err := m.FindGCPBackendService(ctx, scope, name)
		if err != nil {
			return err
		}

		user = m.backendServiceInUse(ctx, rp, name, tg.ARN)
	case driver.GCPBackendBucketCollection:
		user = m.urlMapRefBackendBucket(ctx, name)
	default:
		user = m.gcpResourceInUse(ctx, rp)
	}

	if user == "" {
		return nil
	}

	return cerrors.NewReason(cerrors.FailedPrecondition, reasonResourceInUse,
		"The "+singularOf(collection)+" resource '"+name+"' is already being used by '"+user+"'")
}

// clientName is the name the client gave, which a tag keeps because the driver
// name of a regional resource starts with its region.
func clientName(tags map[string]string, nameTag, fallback string) string {
	if n := tags[nameTag]; n != "" {
		return n
	}

	return fallback
}

// singularOf renders the GCP error-message resource noun for a collection (e.g.
// "targetHttpProxies" → "target_http_proxy"), matching real GCP's
// resourceInUseByAnotherResource phrasing.
func singularOf(collection string) string {
	const groupNoun = "instance_group"

	nouns := map[string]string{
		collHealthChecks: "health_check", collURLMaps: "url_map", driver.GCPBackendBucketCollection: "backend_bucket",
		collSSLCertificates: "ssl_certificate", collTargetHTTPProxies: "target_http_proxy",
		collTargetHTTPSProxies: "target_https_proxy", collInstanceGroups: groupNoun,
		collRegionGroups: groupNoun, collNEGs: "network_endpoint_group",
		collSecurityPolicies: "security_policy", collSSLPolicies: "ssl_policy",
		collTargetTCPProxies: "target_tcp_proxy", collTargetSSLProxies: "target_ssl_proxy",
		collTargetGRPCProxies: "target_grpc_proxy", collHTTPHealthChecks: "http_health_check",
		collHTTPSHealthChecks: "https_health_check", collBackendServices: "backend_service",
	}
	if n, ok := nouns[collection]; ok {
		return n
	}

	return strings.TrimSuffix(collection, "s")
}

// gcpResourceInUse returns the name of a resource still referencing the opaque
// resource being deleted, or "" when the delete is safe. It centralizes the
// per-collection reference-integrity guards so no delete orphans a dependent.
func (m *Mock) gcpResourceInUse(ctx context.Context, rp *place) string {
	https, ssl := collTargetHTTPSProxies, collTargetSSLProxies

	switch rp.Collection {
	case collHealthChecks:
		return m.healthCheckInUse(ctx, rp)
	case collHTTPHealthChecks:
		return m.targetPoolRefHealthCheck(ctx, rp)
	case collURLMaps:
		return m.opaqueRefsField(ctx, rp,
			[]string{collTargetHTTPProxies, https, collTargetGRPCProxies}, fieldURLMap)
	case collSSLCertificates:
		return m.opaqueRefsField(ctx, rp, []string{https, ssl}, fieldSSLCertificates)
	case collSSLPolicies:
		return m.opaqueRefsField(ctx, rp, []string{https, ssl}, fieldSSLPolicy)
	case collSecurityPolicies:
		return m.securityPolicyInUse(ctx, rp)
	case collTargetPools:
		return m.targetPoolInUse(ctx, rp)
	case collTargetHTTPProxies, https, collTargetTCPProxies, ssl, collTargetGRPCProxies,
		collTargetInstances:
		return m.forwardingRuleRefTarget(ctx, rp.Collection, rp.Name)
	case collInstanceGroups, collRegionGroups, collNEGs:
		return m.backendServiceRefGroup(ctx, rp)
	default:
		return ""
	}
}

// targetPoolInUse returns the pool using this one as its backup, or the
// forwarding rule targeting it.
func (m *Mock) targetPoolInUse(ctx context.Context, rp *place) string {
	if pool := m.opaqueRefsField(ctx, rp, []string{collTargetPools}, "backupPool"); pool != "" {
		return pool
	}

	return m.forwardingRuleRefTarget(ctx, rp.Collection, rp.Name)
}

// securityPolicyInUse returns the backend service or backend bucket the policy
// is attached to.
func (m *Mock) securityPolicyInUse(ctx context.Context, rp *place) string {
	tgs, err := m.DescribeTargetGroups(ctx, nil)
	if err != nil {
		return ""
	}

	for i := range tgs {
		tags := tgs[i].Tags
		if tags[driver.GCPServiceScopeTag] != rp.Scope {
			continue
		}

		for _, ref := range []string{tags[driver.GCPServiceSecurityPolicyTag], tags[driver.GCPServiceEdgePolicyTag]} {
			if ref != "" && lastPathSegment(ref) == rp.Name {
				return clientName(tags, driver.GCPServiceNameTag, tgs[i].Name)
			}
		}
	}

	return m.backendBucketRefPolicy(ctx, rp)
}

func (m *Mock) backendBucketRefPolicy(ctx context.Context, rp *place) string {
	if rp.Scope != backendBucketScope {
		return ""
	}

	buckets, err := m.ListGCPBackendBuckets(ctx)
	if err != nil {
		return ""
	}

	for i := range buckets {
		if bodyFieldRefs(buckets[i].Body["edgeSecurityPolicy"], rp.Name) {
			return buckets[i].Name
		}
	}

	return ""
}

// targetPoolRefHealthCheck returns a target pool using the legacy health check.
func (m *Mock) targetPoolRefHealthCheck(ctx context.Context, rp *place) string {
	pools, err := m.ListGCPResources(ctx, collTargetPools, "")
	if err != nil {
		return ""
	}

	for i := range pools {
		if bodyFieldRefs(pools[i].Body[fieldHealthChecks], rp.Name) {
			return pools[i].Name
		}
	}

	return ""
}

// opaqueRefsField returns the name of a same-scope opaque resource (in any of
// collections) whose body member field references rp.Name by trailing
// name, or "" when none does. field may be a scalar string or a list of
// references.
func (m *Mock) opaqueRefsField(ctx context.Context, rp *place, collections []string, field string) string {
	for _, coll := range collections {
		items, err := m.ListGCPResources(ctx, coll, rp.Scope)
		if err != nil {
			continue
		}

		for i := range items {
			if bodyFieldRefs(items[i].Body[field], rp.Name) {
				return items[i].Name
			}
		}
	}

	return ""
}

// bodyFieldRefs reports whether a body member (a scalar reference or a list of
// them) resolves to name by trailing path segment.
func bodyFieldRefs(v any, name string) bool {
	switch t := v.(type) {
	case string:
		return lastPathSegment(t) == name
	case []any:
		for _, e := range t {
			if s, ok := e.(string); ok && lastPathSegment(s) == name {
				return true
			}
		}
	case []string:
		for _, s := range t {
			if lastPathSegment(s) == name {
				return true
			}
		}
	}

	return false
}

// forwardingRuleRefTarget returns the name of a forwarding rule whose target
// is the named resource of collection, or "" when none does.
func (m *Mock) forwardingRuleRefTarget(ctx context.Context, collection, name string) string {
	lbs, err := m.DescribeLoadBalancers(ctx, nil)
	if err != nil {
		return ""
	}

	for i := range lbs {
		target := lbs[i].Tags[driver.GCPRuleTargetTag]
		if lastPathSegment(target) == name && (!strings.Contains(target, "/") || strings.Contains(target, collection+"/")) {
			return clientName(lbs[i].Tags, driver.GCPRuleNameTag, lbs[i].Name)
		}
	}

	return ""
}

// backendServiceRefGroup returns the name of a backend service whose backends[]
// reference the instance group identified by rp (scope + name), or "" when none does.
func (m *Mock) backendServiceRefGroup(ctx context.Context, rp *place) string {
	tgs, err := m.DescribeTargetGroups(ctx, nil)
	if err != nil {
		return ""
	}

	for i := range tgs {
		var backends []driver.GCPBackendRef

		decodeJSONTag(tgs[i].Tags, driver.GCPServiceBackendsTag, &backends)

		for j := range backends {
			if backends[j].Group == "" {
				continue
			}

			// Match the group's scope AND name, not just the trailing name: a
			// same-named instance group in a different zone/region must not be
			// falsely reported as in use.
			coll, scope, name := driver.ParseGCPGroupRef(backends[j].Group)
			if coll == rp.Collection && name == rp.Name && scope == rp.Scope {
				return clientName(tgs[i].Tags, driver.GCPServiceNameTag, tgs[i].Name)
			}
		}
	}

	return ""
}

// backendServiceInUse returns the name of a resource still referencing the
// backend service, or "" when it is safe to delete. A forwarding rule (via its
// linked listener) or a url-map (defaultService / pathMatchers) both pin it.
func (m *Mock) backendServiceInUse(ctx context.Context, rp *place, bsName, tgARN string) string {
	if fr := m.forwardingRuleRefTG(ctx, tgARN); fr != "" {
		return fr
	}

	proxies := []string{collTargetTCPProxies, collTargetSSLProxies}
	if proxy := m.opaqueRefsField(ctx, rp, proxies, fieldService); proxy != "" {
		return proxy
	}

	return m.urlMapRefBackendService(ctx, rp, bsName)
}

// forwardingRuleRefTG returns the name of a forwarding rule whose listener
// targets tgARN, or "" when none does.
func (m *Mock) forwardingRuleRefTG(ctx context.Context, tgARN string) string {
	lbs, err := m.DescribeLoadBalancers(ctx, nil)
	if err != nil {
		return ""
	}

	for i := range lbs {
		listeners, lerr := m.DescribeListeners(ctx, lbs[i].ARN)
		if lerr != nil {
			continue
		}

		for j := range listeners {
			if listeners[j].TargetGroupARN == tgARN {
				return clientName(lbs[i].Tags, driver.GCPRuleNameTag, lbs[i].Name)
			}
		}
	}

	return ""
}

// urlMapRefBackendService returns the name of a same-scope url-map referencing
// bsName (as defaultService or in a pathMatcher), or "" when none does.
func (m *Mock) urlMapRefBackendService(ctx context.Context, rp *place, bsName string) string {
	maps, err := m.ListGCPResources(ctx, collURLMaps, rp.Scope)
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
			if s, ok := val.(string); ok && driver.GCPBackendServiceName(s) == bsName && refInProject(s, project) {
				return true
			}
		}

		if bodyRefsBackendService(val, bsName, project) {
			return true
		}
	}

	return false
}

// healthCheckInUse returns the name of a backend service whose healthChecks[]
// references the health check being deleted, or "" when none does. Refs are
// matched on the scope they name, so a regional backend service using a global
// check pins it, and a same-named check in another scope does not.
func (m *Mock) healthCheckInUse(ctx context.Context, rp *place) string {
	tgs, err := m.DescribeTargetGroups(ctx, nil)
	if err != nil {
		return ""
	}

	scope := rp.Scope

	for i := range tgs {
		refs := tgs[i].Tags[driver.GCPServiceHealthChecksTag]
		if refs == "" {
			continue
		}

		for _, ref := range strings.Split(refs, ",") {
			if lastPathSegment(ref) == rp.Name && hcRefScope(ref, tgs[i].Tags[driver.GCPServiceScopeTag]) == scope &&
				refInProject(ref, rp.Project) {
				return clientName(tgs[i].Tags, driver.GCPServiceNameTag, tgs[i].Name)
			}
		}
	}

	return ""
}

// urlMapRefBackendBucket returns the name of a global url-map whose
// defaultService / pathMatchers[].defaultService / pathRules[].service /
// routeRules[].service names the backend bucket, or "" when none does.
func (m *Mock) urlMapRefBackendBucket(ctx context.Context, name string) string {
	maps, err := m.ListGCPResources(ctx, collURLMaps, backendBucketScope)
	if err != nil {
		return ""
	}

	for i := range maps {
		var refs []namedRef

		collectRefs(maps[i].Body, serviceFields(), &refs)

		for _, ref := range refs {
			if isBackendBucketRef(ref.value) && lastPathSegment(ref.value) == name {
				return maps[i].Name
			}
		}
	}

	return ""
}
