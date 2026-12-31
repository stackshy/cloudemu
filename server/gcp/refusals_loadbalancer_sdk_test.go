package gcp_test

import (
	"context"

	"google.golang.org/api/compute/v1"
	"google.golang.org/api/option"
)

type (
	lbCall    = func(*compute.Service) (any, error)
	refusedDo = func(context.Context, option.ClientOption) error
)

// balancerCall is a Compute Engine call on a project that has one of each part
// of a load balancer: health checks, a security policy, the backend services
// refused-bs and refused-http, a URL map, proxies, a rule on each and pools.
func balancerCall(do lbCall) refusedDo {
	refused := sdkCall(compute.NewService, do)

	return func(ctx context.Context, o option.ClientOption) error {
		_ = sdkCall(compute.NewService, func(s *compute.Service) (any, error) {
			_, _ = s.HealthChecks.Insert(refusedProject, &compute.HealthCheck{Name: "refused-hc", Type: "TCP"}).Do()
			_, _ = s.HttpHealthChecks.Insert(refusedProject, &compute.HttpHealthCheck{Name: "refused-legacy"}).Do()
			_, _ = s.SecurityPolicies.Insert(refusedProject, &compute.SecurityPolicy{Name: "refused-edge", Type: "CLOUD_ARMOR_EDGE"}).Do()
			_, _ = s.InstanceGroups.Insert(refusedProject, refusedZone, &compute.InstanceGroup{Name: "refused-ig"}).Do()
			_, _ = s.BackendServices.Insert(refusedProject, &compute.BackendService{
				Name: "refused-bs", Protocol: "TCP", LoadBalancingScheme: "EXTERNAL",
				HealthChecks: []string{"global/healthChecks/refused-hc"},
				Backends:     []*compute.Backend{{Group: "projects/demo/zones/" + refusedZone + "/instanceGroups/refused-ig"}},
			}).Do()
			_, _ = s.BackendServices.AddSignedUrlKey(refusedProject, "refused-bs", signedKey("key-one")).Do()
			_, _ = s.BackendServices.Insert(refusedProject, &compute.BackendService{Name: "refused-http", Protocol: "HTTP"}).Do()
			_, _ = s.UrlMaps.Insert(refusedProject, &compute.UrlMap{
				Name: "refused-map", DefaultService: "global/backendServices/refused-http",
			}).Do()
			_, _ = s.TargetHttpProxies.Insert(refusedProject, &compute.TargetHttpProxy{
				Name: "refused-proxy", UrlMap: "global/urlMaps/refused-map",
			}).Do()
			_, _ = s.TargetPools.Insert(refusedProject, refusedRegion, &compute.TargetPool{Name: "refused-pool"}).Do()

			return s.GlobalForwardingRules.Insert(refusedProject, &compute.ForwardingRule{
				Name: "refused-rule", PortRange: "80", Target: "projects/demo/global/targetHttpProxies/refused-proxy",
			}).Do()
		})(ctx, o)

		return refused(ctx, o)
	}
}

func signedKey(name string) *compute.SignedUrlKey {
	return &compute.SignedUrlKey{KeyName: name, KeyValue: "AAAAAAAAAAAAAAAAAAAAAA=="}
}

func badBackendServices() []refusal {
	insert := func(b *compute.BackendService) refusedDo {
		return balancerCall(func(s *compute.Service) (any, error) { return s.BackendServices.Insert(refusedProject, b).Do() })
	}
	regional := func(b *compute.BackendService) refusedDo {
		return balancerCall(func(s *compute.Service) (any, error) {
			return s.RegionBackendServices.Insert(refusedProject, refusedRegion, b).Do()
		})
	}
	key := func(k *compute.SignedUrlKey) refusedDo {
		return balancerCall(func(s *compute.Service) (any, error) {
			return s.BackendServices.AddSignedUrlKey(refusedProject, "refused-bs", k).Do()
		})
	}

	return []refusal{
		{"backend service without a name", insert(&compute.BackendService{})},
		{"backend service that exists", insert(&compute.BackendService{Name: "refused-bs"})},
		{"backend service of a missing health check", insert(&compute.BackendService{
			Name: "b", HealthChecks: []string{"global/healthChecks/none"},
		})},
		{"backend service with a regional health check", insert(&compute.BackendService{
			Name: "b", HealthChecks: []string{"regions/us-central1/healthChecks/none"},
		})},
		{"regional backend service with a global health check", regional(&compute.BackendService{
			Name: "b", LoadBalancingScheme: "EXTERNAL_MANAGED", HealthChecks: []string{"global/healthChecks/refused-hc"},
		})},
		{"backend service balancing mode", insert(&compute.BackendService{
			Name: "b", Backends: []*compute.Backend{{BalancingMode: "BAD"}},
		})},
		{"backend service of a missing group", insert(&compute.BackendService{
			Name: "b", Backends: []*compute.Backend{{Group: "projects/demo/zones/" + refusedZone + "/instanceGroups/none"}},
		})},
		{"backend service missing", balancerCall(func(s *compute.Service) (any, error) {
			return s.BackendServices.Get(refusedProject, "none").Do()
		})},
		{"backend service patch missing", balancerCall(func(s *compute.Service) (any, error) {
			return s.BackendServices.Patch(refusedProject, "none", &compute.BackendService{TimeoutSec: 5}).Do()
		})},
		{"backend service patch health check", balancerCall(func(s *compute.Service) (any, error) {
			return s.BackendServices.Patch(refusedProject, "refused-bs", &compute.BackendService{
				HealthChecks: []string{"global/healthChecks/none"},
			}).Do()
		})},
		{"backend service in use", balancerCall(func(s *compute.Service) (any, error) {
			return s.BackendServices.Delete(refusedProject, "refused-http").Do()
		})},
		{"backend service delete missing", balancerCall(func(s *compute.Service) (any, error) {
			return s.BackendServices.Delete(refusedProject, "none").Do()
		})},
		{"backend service of a missing policy", balancerCall(func(s *compute.Service) (any, error) {
			return s.BackendServices.SetSecurityPolicy(refusedProject, "refused-bs", &compute.SecurityPolicyReference{
				SecurityPolicy: "global/securityPolicies/none",
			}).Do()
		})},
		{"backend service of an edge policy", balancerCall(func(s *compute.Service) (any, error) {
			return s.BackendServices.SetSecurityPolicy(refusedProject, "refused-bs", &compute.SecurityPolicyReference{
				SecurityPolicy: "global/securityPolicies/refused-edge",
			}).Do()
		})},
		{"signed key name", key(signedKey("Bad_Name"))},
		{"signed key value", key(&compute.SignedUrlKey{KeyName: "k", KeyValue: "AA"})},
		{"signed key that exists", key(signedKey("key-one"))},
		{"signed key without a name", balancerCall(func(s *compute.Service) (any, error) {
			return s.BackendServices.DeleteSignedUrlKey(refusedProject, "refused-bs", "").Do()
		})},
		{"signed key delete missing", balancerCall(func(s *compute.Service) (any, error) {
			return s.BackendServices.DeleteSignedUrlKey(refusedProject, "refused-bs", "none").Do()
		})},
		{"signed key of a missing backend service", balancerCall(func(s *compute.Service) (any, error) {
			return s.BackendServices.AddSignedUrlKey(refusedProject, "none", signedKey("k")).Do()
		})},
		{"fourth signed key", balancerCall(func(s *compute.Service) (any, error) {
			for _, name := range []string{"key-two", "key-three"} {
				if _, err := s.BackendServices.AddSignedUrlKey(refusedProject, "refused-bs", signedKey(name)).Do(); err != nil {
					return nil, err
				}
			}

			return s.BackendServices.AddSignedUrlKey(refusedProject, "refused-bs", signedKey("key-four")).Do()
		})},
	}
}

func badForwardingRules() []refusal {
	insert := func(f *compute.ForwardingRule) refusedDo {
		return balancerCall(func(s *compute.Service) (any, error) { return s.GlobalForwardingRules.Insert(refusedProject, f).Do() })
	}
	regional := func(f *compute.ForwardingRule) refusedDo {
		return balancerCall(func(s *compute.Service) (any, error) {
			return s.ForwardingRules.Insert(refusedProject, refusedRegion, f).Do()
		})
	}
	target := func(name, ref string) refusedDo {
		return balancerCall(func(s *compute.Service) (any, error) {
			return s.GlobalForwardingRules.SetTarget(refusedProject, name, &compute.TargetReference{Target: ref}).Do()
		})
	}

	return []refusal{
		{"rule without a name", insert(&compute.ForwardingRule{})},
		{"rule that exists", insert(&compute.ForwardingRule{Name: "refused-rule"})},
		{"rule with ports and all ports", regional(&compute.ForwardingRule{Name: "r", AllPorts: true, Ports: []string{"80"}})},
		{"rule with six ports", regional(&compute.ForwardingRule{Name: "r", Ports: []string{"1", "2", "3", "4", "5", "6"}})},
		{"rule to a missing proxy", insert(&compute.ForwardingRule{Name: "r", Target: "projects/demo/global/targetHttpProxies/none"})},
		{"rule to a missing instance", regional(&compute.ForwardingRule{
			Name: "r", Target: "projects/demo/zones/" + refusedZone + "/targetInstances/none",
		})},
		{"rule to a missing backend service", insert(&compute.ForwardingRule{Name: "r", BackendService: "global/backendServices/none"})},
		{"rule to a backend service of another project", insert(&compute.ForwardingRule{
			Name: "r", BackendService: "projects/other/global/backendServices/refused-bs",
		})},
		{"regional rule to all APIs", regional(&compute.ForwardingRule{Name: "r", Target: "all-apis", Network: refusedNetwork})},
		{"rule to all APIs without a network", insert(&compute.ForwardingRule{Name: "r", Target: "all-apis"})},
		{"rule to all APIs with a scheme", insert(&compute.ForwardingRule{
			Name: "r", Target: "all-apis", Network: refusedNetwork, LoadBalancingScheme: "INTERNAL",
		})},
		{"rule to an attachment of another region", regional(&compute.ForwardingRule{
			Name: "r", Network: refusedNetwork, Target: "projects/demo/regions/us-east1/serviceAttachments/a",
		})},
		{"rule to a missing attachment", regional(&compute.ForwardingRule{
			Name: "r", Network: refusedNetwork, Target: "projects/demo/regions/us-central1/serviceAttachments/none",
		})},
		{"rule missing", balancerCall(func(s *compute.Service) (any, error) {
			return s.GlobalForwardingRules.Get(refusedProject, "none").Do()
		})},
		{"rule delete missing", balancerCall(func(s *compute.Service) (any, error) {
			return s.GlobalForwardingRules.Delete(refusedProject, "none").Do()
		})},
		{"rule without a new target", target("refused-rule", "")},
		{"rule to a target of another type", target("refused-rule", "projects/demo/global/targetTcpProxies/p")},
		{"rule to a missing new target", target("refused-rule", "projects/demo/global/targetHttpProxies/none")},
		{"missing rule to a new target", target("none", "projects/demo/global/targetHttpProxies/refused-proxy")},
	}
}

func badBalancerParts() []refusal {
	bucket := func(b *compute.BackendBucket) refusedDo {
		return balancerCall(func(s *compute.Service) (any, error) { return s.BackendBuckets.Insert(refusedProject, b).Do() })
	}

	return []refusal{
		{"health check without a name", balancerCall(func(s *compute.Service) (any, error) {
			return s.HealthChecks.Insert(refusedProject, &compute.HealthCheck{Type: "TCP"}).Do()
		})},
		{"health check in use", balancerCall(func(s *compute.Service) (any, error) {
			return s.HealthChecks.Delete(refusedProject, "refused-hc").Do()
		})},
		{"instance group in use", balancerCall(func(s *compute.Service) (any, error) {
			return s.InstanceGroups.Delete(refusedProject, refusedZone, "refused-ig").Do()
		})},
		{"url map of a missing service", balancerCall(func(s *compute.Service) (any, error) {
			return s.UrlMaps.Insert(refusedProject, &compute.UrlMap{Name: "m", DefaultService: "global/backendServices/none"}).Do()
		})},
		{"url map of a missing bucket", balancerCall(func(s *compute.Service) (any, error) {
			return s.UrlMaps.Insert(refusedProject, &compute.UrlMap{Name: "m", DefaultService: "global/backendBuckets/none"}).Do()
		})},
		{"url map in use", balancerCall(func(s *compute.Service) (any, error) {
			return s.UrlMaps.Delete(refusedProject, "refused-map").Do()
		})},
		{"url map cache path", balancerCall(func(s *compute.Service) (any, error) {
			return s.UrlMaps.InvalidateCache(refusedProject, "refused-map", &compute.CacheInvalidationRule{Path: "images"}).Do()
		})},
		{"missing url map cache path", balancerCall(func(s *compute.Service) (any, error) {
			return s.UrlMaps.InvalidateCache(refusedProject, "none", &compute.CacheInvalidationRule{Path: "/images"}).Do()
		})},
		{"proxy of a missing url map", balancerCall(func(s *compute.Service) (any, error) {
			return s.TargetHttpProxies.Insert(refusedProject, &compute.TargetHttpProxy{Name: "p", UrlMap: "global/urlMaps/none"}).Do()
		})},
		{"proxy to a missing url map", balancerCall(func(s *compute.Service) (any, error) {
			return s.TargetHttpProxies.SetUrlMap(refusedProject, "refused-proxy", &compute.UrlMapReference{UrlMap: "global/urlMaps/none"}).Do()
		})},
		{"proxy of a missing certificate", balancerCall(func(s *compute.Service) (any, error) {
			return s.TargetHttpsProxies.Insert(refusedProject, &compute.TargetHttpsProxy{
				Name: "p", UrlMap: "global/urlMaps/refused-map", SslCertificates: []string{"global/sslCertificates/none"},
			}).Do()
		})},
		{"grpc proxy of an http service", balancerCall(func(s *compute.Service) (any, error) {
			return s.TargetGrpcProxies.Insert(refusedProject, &compute.TargetGrpcProxy{Name: "p", UrlMap: "global/urlMaps/refused-map"}).Do()
		})},
		{"proxy in use", balancerCall(func(s *compute.Service) (any, error) {
			return s.TargetHttpProxies.Delete(refusedProject, "refused-proxy").Do()
		})},
		{"pool of a missing health check", balancerCall(func(s *compute.Service) (any, error) {
			return s.TargetPools.AddHealthCheck(refusedProject, refusedRegion, "refused-pool", &compute.TargetPoolsAddHealthCheckRequest{
				HealthChecks: []*compute.HealthCheckReference{{HealthCheck: "projects/demo/global/httpHealthChecks/none"}},
			}).Do()
		})},
		{"pool to a missing backup", balancerCall(func(s *compute.Service) (any, error) {
			return s.TargetPools.SetBackup(refusedProject, refusedRegion, "refused-pool", &compute.TargetReference{Target: "none"}).
				FailoverRatio(0.5).Do()
		})},
		{"pool failover ratio", balancerCall(func(s *compute.Service) (any, error) {
			return s.TargetPools.SetBackup(refusedProject, refusedRegion, "refused-pool", &compute.TargetReference{Target: "refused-pool"}).
				FailoverRatio(2).Do()
		})},
		{"backend bucket name", bucket(&compute.BackendBucket{Name: "Bad_Name", BucketName: "b"})},
		{"backend bucket of a missing bucket", bucket(&compute.BackendBucket{Name: "b", BucketName: "none"})},
		{"backend bucket in use", balancerCall(func(s *compute.Service) (any, error) {
			_, _ = s.BackendBuckets.Insert(refusedProject, &compute.BackendBucket{Name: "refused-bb", BucketName: "refusal-assets"}).Do()
			_, _ = s.UrlMaps.Insert(refusedProject, &compute.UrlMap{Name: "m", DefaultService: "global/backendBuckets/refused-bb"}).Do()

			return s.BackendBuckets.Delete(refusedProject, "refused-bb").Do()
		})},
		{"attachment name", balancerCall(func(s *compute.Service) (any, error) {
			return s.ServiceAttachments.Insert(refusedProject, refusedRegion, &compute.ServiceAttachment{Name: "Bad_Name"}).Do()
		})},
	}
}
