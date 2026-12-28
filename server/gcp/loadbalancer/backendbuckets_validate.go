package loadbalancer

import (
	"math"

	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

// Cloud CDN defaults, from the BackendBucketCdnPolicy field docs in
// cloud.google.com/go/compute/apiv1/computepb (compute v1.60.0).
const (
	// defaultCDNTTL is the documented defaultTtl and clientTtl (1 hour) for a
	// mode that uses them.
	defaultCDNTTL = 3600

	fieldCacheMode = "cacheMode"

	fieldService        = "service"
	fieldDefaultService = "defaultService"
)

// applyBackendBucketDefaults fills cdnPolicy.cacheMode with the documented
// default (CACHE_ALL_STATIC) when Cloud CDN is enabled or a cdnPolicy is given
// without one, then the TTLs the chosen mode uses (applyCDNTTLDefaults).
func applyBackendBucketDefaults(body map[string]any) {
	enabled, _ := body["enableCdn"].(bool)
	policy, hasPolicy := body["cdnPolicy"].(map[string]any)

	if !enabled && !hasPolicy {
		return
	}

	if !hasPolicy {
		policy = map[string]any{}
		body["cdnPolicy"] = policy
	}

	if _, ok := policy[fieldCacheMode]; !ok {
		policy[fieldCacheMode] = lbdriver.GCPCacheAllStatic
	}

	applyCDNTTLDefaults(policy)
}

// applyCDNTTLDefaults fills the TTLs GCP reports for a cacheMode when the
// caller left them out: CACHE_ALL_STATIC gets defaultTtl 3600, maxTtl 86400 and
// clientTtl 3600; FORCE_CACHE_ALL gets defaultTtl and clientTtl 3600 (it has no
// maxTtl); USE_ORIGIN_HEADERS gets none, because it takes every TTL from the
// origin. A filled defaultTtl/clientTtl never exceeds an explicit smaller
// maxTtl, so a default can never be the reason a request is refused.
func applyCDNTTLDefaults(policy map[string]any) {
	mode, _ := policy[fieldCacheMode].(string)
	if mode == lbdriver.GCPUseOriginHeaders {
		return
	}

	limit := int64(math.MaxInt64)

	if mode == lbdriver.GCPCacheAllStatic {
		if _, ok := policy[lbdriver.GCPMaxTTLField]; !ok {
			policy[lbdriver.GCPMaxTTLField] = float64(lbdriver.GCPDefaultCDNMaxTTL)
		}

		if m, ok := lbdriver.GCPInt64(policy[lbdriver.GCPMaxTTLField]); ok {
			limit = m
		}
	}

	for _, f := range []string{lbdriver.GCPDefaultTTLField, lbdriver.GCPClientTTLField} {
		if _, ok := policy[f]; !ok {
			policy[f] = float64(min(defaultCDNTTL, limit))
		}
	}
}

// dropTTLsForbiddenByMode removes, from a merge-patched cdnPolicy, the TTLs the
// new cacheMode forbids that the patch itself did not send. Switching a stored
// CACHE_ALL_STATIC policy (which carries defaulted TTLs) to USE_ORIGIN_HEADERS
// must not be refused over TTLs the caller never chose; a TTL the patch does
// send is still validated.
func dropTTLsForbiddenByMode(next, patch map[string]any) {
	patchPolicy, _ := patch["cdnPolicy"].(map[string]any)
	if _, changed := patchPolicy[fieldCacheMode]; !changed {
		return
	}

	policy, _ := next["cdnPolicy"].(map[string]any)
	mode, _ := policy[fieldCacheMode].(string)

	for _, f := range lbdriver.GCPCDNTTLsForbiddenBy(mode) {
		if _, sent := patchPolicy[f]; !sent {
			delete(policy, f)
		}
	}
}
