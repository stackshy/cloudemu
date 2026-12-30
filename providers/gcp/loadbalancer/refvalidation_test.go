package loadbalancer

import (
	"context"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

const refRegion = "us-central1"

type fakeBuckets []storagedriver.BucketInfo

func (f fakeBuckets) ListBuckets(context.Context) ([]storagedriver.BucketInfo, error) { return f, nil }

func wantRefusal(t *testing.T, err error, want string) {
	t.Helper()

	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("err = %v, want %q", err, want)
	}
}

func TestBackendServiceReferences(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()

	_, err := m.CreateTargetGroup(ctx, driver.TargetGroupConfig{Name: driver.GCPScopedName("global", "web")})
	requireNoError(t, err)

	wantRefusal(t, m.CheckNewGCPBackendService(ctx, "global", "web", &driver.GCPBackendServiceRefs{}), "backend service web already exists")
	requireNoError(t, m.CheckNewGCPBackendService(ctx, refRegion, "web", &driver.GCPBackendServiceRefs{}))

	for want, refs := range map[string]*driver.GCPBackendServiceRefs{
		"The referenced health check resource cannot be found": {HealthChecks: []string{"none"}},
		"backends[0].balancingMode":                            {Backends: []driver.GCPBackendRef{{BalancingMode: "BAD"}}},
		"backends[0].group": {Backends: []driver.GCPBackendRef{
			{Group: "projects/p/zones/us-central1-a/instanceGroups/none"},
		}},
	} {
		wantRefusal(t, m.CheckNewGCPBackendService(ctx, "global", "new", refs), want)
		wantRefusal(t, m.CheckGCPBackendServicePatch(ctx, "global", "web", refs), want)
	}

	wantRefusal(t, m.CheckNewGCPBackendService(ctx, refRegion, "new", &driver.GCPBackendServiceRefs{
		Scheme: "EXTERNAL_MANAGED", HealthChecks: []string{"global/healthChecks/hc"},
	}), "must use a regional health check")
	wantRefusal(t, m.CheckGCPSecurityPolicy(ctx, "global", "none", "CLOUD_ARMOR"), "security_policy resource cannot be found")
	requireNoError(t, m.CheckGCPSecurityPolicy(ctx, "global", "", "CLOUD_ARMOR"))
}

func TestForwardingRuleReferences(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()

	for want, rule := range map[string]*driver.GCPForwardingRuleRefs{
		"portRange and ports cannot be used with allPorts": {AllPorts: true, Ports: 1},
		"too many ports":                                      {Ports: 6},
		"targetHttpProxies/none":                              {Target: "global/targetHttpProxies/none"},
		"A network must be specified":                         {Target: "all-apis"},
		"The load balancing scheme must be empty":             {Target: "all-apis", Network: "n", Scheme: "EXTERNAL"},
		"service attachment target must be in the forwarding": {Target: "projects/p/regions/us-east1/serviceAttachments/a", Network: "n"},
	} {
		wantRefusal(t, m.CheckNewGCPForwardingRule(ctx, "global", "fr", rule), want)
	}

	wantRefusal(t, m.CheckNewGCPForwardingRule(ctx, refRegion, "fr", &driver.GCPForwardingRuleRefs{Target: "vpc-sc"}),
		"only valid on a global forwarding rule")
	wantRefusal(t, m.CheckGCPRuleTarget(ctx, "global", "fr", ""), "Required field 'target' not specified")
	wantRefusal(t, m.CheckGCPRuleTarget(ctx, "global", "fr", "x"), "not found")
	requireNoError(t, m.CheckNewGCPForwardingRule(ctx, "global", "fr", &driver.GCPForwardingRuleRefs{}))
}

func TestResourceReferences(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()

	wantRefusal(t, m.CheckNewGCPResource(ctx, collURLMaps, "global", map[string]any{}), "name required")

	for collection, body := range map[string]map[string]any{
		collURLMaps: {"pathMatchers": []any{map[string]any{"defaultService": "global/backendServices/none"}}},
		// A certificate list is walked too, not only the string fields.
		collTargetHTTPSProxies: {"sslCertificates": []any{"global/sslCertificates/none"}},
		collTargetHTTPProxies:  {"urlMap": "global/urlMaps/none"},
		collTargetPools:        {"healthChecks": []any{"global/httpHealthChecks/none"}},
	} {
		wantRefusal(t, m.CheckGCPReferences(ctx, collection, "global", body), "cannot be found")
	}

	wantRefusal(t, m.CheckGCPPoolBackup(ctx, refRegion, "none", nil), "cannot be found")
	requireNoError(t, m.CheckGCPPoolBackup(ctx, refRegion, "", nil))
	wantRefusal(t, m.CheckGCPCachePath(ctx, "x", nil), "must start with '/'")
	requireNoError(t, m.CheckGCPCachePath(ctx, "", []string{"tag"}))
}

func TestBackendBucketNeedsItsBucket(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()

	requireNoError(t, m.CheckGCPStorageBucket(ctx, "none"))
	m.SetBuckets(fakeBuckets{{Name: "site"}})
	requireNoError(t, m.CheckGCPStorageBucket(ctx, "site"))
	wantRefusal(t, m.CheckGCPStorageBucket(ctx, "none"), "Cloud Storage bucket cannot be found")

	res := func(bucket string) driver.GCPResource {
		return driver.GCPResource{Name: "bb", Body: map[string]any{"name": "bb", "bucketName": bucket}}
	}

	wantRefusal(t, m.InsertGCPBackendBucket(ctx, res("none")), "Cloud Storage bucket cannot be found")
	requireNoError(t, m.InsertGCPBackendBucket(ctx, res("site")))
}

func TestSignedURLKeys(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()
	key := func(name string) driver.GCPSignedURLKey {
		return driver.GCPSignedURLKey{KeyName: name, KeyValue: "AAAAAAAAAAAAAAAAAAAAAA=="}
	}

	requireNoError(t, m.InsertGCPBackendBucket(ctx, driver.GCPResource{
		Name: "bb", Body: map[string]any{"name": "bb", "bucketName": "site"},
	}))

	const coll = driver.GCPBackendBucketCollection

	for _, k := range []string{"k1", "k2", "k3"} {
		requireNoError(t, m.AddGCPSignedURLKey(ctx, coll, "global", "bb", key(k)))
	}

	for _, k := range []driver.GCPSignedURLKey{key("k1"), key("k4"), {KeyName: "k5", KeyValue: "short"}} {
		wantRefusal(t, m.AddGCPSignedURLKey(ctx, coll, "global", "bb", k), "")
	}

	requireNoError(t, m.DeleteGCPSignedURLKey(ctx, coll, "global", "bb", "k1"))
	wantRefusal(t, m.DeleteGCPSignedURLKey(ctx, coll, "global", "bb", "k1"), "")
	requireNoError(t, m.AddGCPSignedURLKey(ctx, coll, "global", "bb", key("k4")))
}
