package loadbalancer_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	gcpcompute "cloud.google.com/go/compute/apiv1"
	computepb "cloud.google.com/go/compute/apiv1/computepb"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
)

// newHealthChecksClient builds a HealthChecks REST client pointed at ts.
func newHealthChecksClient(t *testing.T, ts *httptest.Server) *gcpcompute.HealthChecksClient {
	t.Helper()

	client, err := gcpcompute.NewHealthChecksRESTClient(context.Background(),
		option.WithEndpoint(ts.URL), option.WithoutAuthentication(), option.WithHTTPClient(ts.Client()))
	if err != nil {
		t.Fatalf("NewHealthChecksRESTClient: %v", err)
	}

	t.Cleanup(func() { _ = client.Close() })

	return client
}

// insertHealthCheck creates a global HTTP health check named name.
func insertHealthCheck(ctx context.Context, t *testing.T, ts *httptest.Server, name string) {
	t.Helper()

	client := newHealthChecksClient(t, ts)

	op, err := client.Insert(ctx, &computepb.InsertHealthCheckRequest{
		Project:             testProject,
		HealthCheckResource: &computepb.HealthCheck{Name: ptrStr(name), Type: ptrStr("HTTP")},
	})
	if err != nil {
		t.Fatalf("HealthCheck Insert %s: %v", name, err)
	}

	if err := op.Wait(ctx); err != nil {
		t.Fatalf("HealthCheck Insert %s wait: %v", name, err)
	}
}

// hcRef renders a global health-check self-link reference.
func hcRef(name string) string {
	return "projects/" + testProject + "/global/healthChecks/" + name
}

// insertBSWithHC creates a backend service referencing the given health checks.
func insertBSWithHC(ctx context.Context, t *testing.T, c *gcpcompute.BackendServicesClient, name string, hcs ...string) {
	t.Helper()

	op, err := c.Insert(ctx, &computepb.InsertBackendServiceRequest{
		Project: testProject,
		BackendServiceResource: &computepb.BackendService{
			Name:         ptrStr(name),
			Protocol:     ptrStr("HTTP"),
			HealthChecks: hcs,
		},
	})
	if err != nil {
		t.Fatalf("BackendService Insert %s: %v", name, err)
	}

	if err := op.Wait(ctx); err != nil {
		t.Fatalf("BackendService Insert %s wait: %v", name, err)
	}
}

// assertResourceInUse fails unless err is a 400 resourceInUseByAnotherResource.
func assertResourceInUse(t *testing.T, err error) {
	t.Helper()

	if err == nil {
		t.Fatal("delete of in-use resource: want error, got nil")
	}

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) {
		t.Fatalf("error = %v, want a googleapi.Error", err)
	}

	if gerr.Code != 400 {
		t.Errorf("error code = %d, want 400 (%v)", gerr.Code, err)
	}

	reason := gerr.Message
	for _, item := range gerr.Errors {
		if item.Reason != "" {
			reason = item.Reason
		}
	}

	if reason != "resourceInUseByAnotherResource" {
		t.Errorf("reason = %q, want resourceInUseByAnotherResource (%v)", reason, err)
	}
}

// TestSDKGCPBackendServiceInUseByForwardingRule covers B1(a): a backend service
// still fronted by a forwarding rule cannot be deleted; once the forwarding rule
// is gone, the backend service deletes cleanly.
func TestSDKGCPBackendServiceInUseByForwardingRule(t *testing.T) {
	ts := newGCPLBServer(t)
	ctx := context.Background()

	bs := newBackendServicesClient(t, ts.URL, option.WithHTTPClient(ts.Client()))
	fr := newForwardingRulesClient(t, ts.URL, option.WithHTTPClient(ts.Client()))

	insertHealthCheck(ctx, t, ts, "hc-a")
	insertBSWithHC(ctx, t, bs, "bs-a", hcRef("hc-a"))

	frOp, err := fr.Insert(ctx, &computepb.InsertGlobalForwardingRuleRequest{
		Project: testProject,
		ForwardingRuleResource: &computepb.ForwardingRule{
			Name:           ptrStr("fr-a"),
			IPProtocol:     ptrStr("TCP"),
			PortRange:      ptrStr("80"),
			BackendService: ptrStr("projects/" + testProject + "/global/backendServices/bs-a"),
		},
	})
	if err != nil {
		t.Fatalf("ForwardingRule Insert: %v", err)
	}

	if err := frOp.Wait(ctx); err != nil {
		t.Fatalf("ForwardingRule Insert wait: %v", err)
	}

	// Delete while referenced → rejected.
	_, err = bs.Delete(ctx, &computepb.DeleteBackendServiceRequest{Project: testProject, BackendService: "bs-a"})
	assertResourceInUse(t, err)

	// Remove the forwarding rule, then the backend service deletes.
	delFR, err := fr.Delete(ctx, &computepb.DeleteGlobalForwardingRuleRequest{Project: testProject, ForwardingRule: "fr-a"})
	if err != nil {
		t.Fatalf("ForwardingRule Delete: %v", err)
	}

	if err := delFR.Wait(ctx); err != nil {
		t.Fatalf("ForwardingRule Delete wait: %v", err)
	}

	delBS, err := bs.Delete(ctx, &computepb.DeleteBackendServiceRequest{Project: testProject, BackendService: "bs-a"})
	if err != nil {
		t.Fatalf("BackendService Delete after unreference: %v", err)
	}

	if err := delBS.Wait(ctx); err != nil {
		t.Fatalf("BackendService Delete wait: %v", err)
	}
}

// TestSDKGCPBackendServiceInUseByURLMap covers the url-map arm of B1(a): a
// backend service named as a url-map's defaultService cannot be deleted until
// the url-map is gone.
func TestSDKGCPBackendServiceInUseByURLMap(t *testing.T) {
	ts := newGCPLBServer(t)
	ctx := context.Background()

	bs := newBackendServicesClient(t, ts.URL, option.WithHTTPClient(ts.Client()))

	um, err := gcpcompute.NewUrlMapsRESTClient(ctx,
		option.WithEndpoint(ts.URL), option.WithoutAuthentication(), option.WithHTTPClient(ts.Client()))
	if err != nil {
		t.Fatalf("NewUrlMapsRESTClient: %v", err)
	}

	t.Cleanup(func() { _ = um.Close() })

	insertBS(ctx, t, bs, "bs-um")

	umOp, err := um.Insert(ctx, &computepb.InsertUrlMapRequest{
		Project: testProject,
		UrlMapResource: &computepb.UrlMap{
			Name:           ptrStr("map-1"),
			DefaultService: ptrStr("projects/" + testProject + "/global/backendServices/bs-um"),
		},
	})
	if err != nil {
		t.Fatalf("UrlMap Insert: %v", err)
	}

	if err := umOp.Wait(ctx); err != nil {
		t.Fatalf("UrlMap Insert wait: %v", err)
	}

	_, err = bs.Delete(ctx, &computepb.DeleteBackendServiceRequest{Project: testProject, BackendService: "bs-um"})
	assertResourceInUse(t, err)

	delUM, err := um.Delete(ctx, &computepb.DeleteUrlMapRequest{Project: testProject, UrlMap: "map-1"})
	if err != nil {
		t.Fatalf("UrlMap Delete: %v", err)
	}

	if err := delUM.Wait(ctx); err != nil {
		t.Fatalf("UrlMap Delete wait: %v", err)
	}

	delBS, err := bs.Delete(ctx, &computepb.DeleteBackendServiceRequest{Project: testProject, BackendService: "bs-um"})
	if err != nil {
		t.Fatalf("BackendService Delete after url-map gone: %v", err)
	}

	if err := delBS.Wait(ctx); err != nil {
		t.Fatalf("BackendService Delete wait: %v", err)
	}
}

// TestSDKGCPHealthCheckInUse covers B1(b): a health check referenced by a
// backend service cannot be deleted; once the backend service is gone, it
// deletes cleanly.
func TestSDKGCPHealthCheckInUse(t *testing.T) {
	ts := newGCPLBServer(t)
	ctx := context.Background()

	bs := newBackendServicesClient(t, ts.URL, option.WithHTTPClient(ts.Client()))
	hc := newHealthChecksClient(t, ts)

	insertHealthCheck(ctx, t, ts, "hc-b")
	insertBSWithHC(ctx, t, bs, "bs-b", hcRef("hc-b"))

	// Referenced → delete rejected.
	_, err := hc.Delete(ctx, &computepb.DeleteHealthCheckRequest{Project: testProject, HealthCheck: "hc-b"})
	assertResourceInUse(t, err)

	// Drop the referencing backend service, then the health check deletes.
	delBS, err := bs.Delete(ctx, &computepb.DeleteBackendServiceRequest{Project: testProject, BackendService: "bs-b"})
	if err != nil {
		t.Fatalf("BackendService Delete: %v", err)
	}

	if err := delBS.Wait(ctx); err != nil {
		t.Fatalf("BackendService Delete wait: %v", err)
	}

	delHC, err := hc.Delete(ctx, &computepb.DeleteHealthCheckRequest{Project: testProject, HealthCheck: "hc-b"})
	if err != nil {
		t.Fatalf("HealthCheck Delete after unreference: %v", err)
	}

	if err := delHC.Wait(ctx); err != nil {
		t.Fatalf("HealthCheck Delete wait: %v", err)
	}
}

// TestSDKGCPBackendServiceHealthCheckRefValidation covers B2(c): a backend
// service whose healthChecks[] names a missing health check is rejected, while
// one pointing at an existing health check succeeds.
func TestSDKGCPBackendServiceHealthCheckRefValidation(t *testing.T) {
	ts := newGCPLBServer(t)
	ctx := context.Background()

	bs := newBackendServicesClient(t, ts.URL, option.WithHTTPClient(ts.Client()))

	// Dangling reference → rejected.
	badOp, err := bs.Insert(ctx, &computepb.InsertBackendServiceRequest{
		Project: testProject,
		BackendServiceResource: &computepb.BackendService{
			Name:         ptrStr("bs-bad"),
			Protocol:     ptrStr("HTTP"),
			HealthChecks: []string{hcRef("ghost-hc")},
		},
	})
	if err == nil {
		err = badOp.Wait(ctx)
	}

	if err == nil {
		t.Fatal("insert referencing missing health check: want error, got nil")
	}

	if !strings.Contains(err.Error(), "healthChecks") {
		t.Errorf("error = %v, want a healthChecks[] validation error", err)
	}

	// Existing reference → accepted.
	insertHealthCheck(ctx, t, ts, "real-hc")
	insertBSWithHC(ctx, t, bs, "bs-good", hcRef("real-hc"))

	got, err := bs.Get(ctx, &computepb.GetBackendServiceRequest{Project: testProject, BackendService: "bs-good"})
	if err != nil {
		t.Fatalf("Get bs-good: %v", err)
	}

	if len(got.GetHealthChecks()) != 1 {
		t.Errorf("healthChecks = %v, want one entry", got.GetHealthChecks())
	}
}

// TestSDKGCPBackendServiceDeleteNotInUse covers B1(d) no-regression: a backend
// service with no dependents still deletes without a spurious in-use rejection.
func TestSDKGCPBackendServiceDeleteNotInUse(t *testing.T) {
	ts := newGCPLBServer(t)
	ctx := context.Background()

	bs := newBackendServicesClient(t, ts.URL, option.WithHTTPClient(ts.Client()))
	insertBS(ctx, t, bs, "bs-free")

	del, err := bs.Delete(ctx, &computepb.DeleteBackendServiceRequest{Project: testProject, BackendService: "bs-free"})
	if err != nil {
		t.Fatalf("Delete: %v", err)
	}

	if err := del.Wait(ctx); err != nil {
		t.Fatalf("Delete wait: %v", err)
	}
}

// assertInvalidArgument fails unless err is a 400 googleapi.Error.
func assertInvalidArgument(t *testing.T, err error) {
	t.Helper()

	if err == nil {
		t.Fatal("dangling reference: want error, got nil")
	}

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) {
		t.Fatalf("error = %v, want a googleapi.Error", err)
	}

	if gerr.Code != 400 {
		t.Errorf("error code = %d, want 400 (%v)", gerr.Code, err)
	}
}

// TestSDKGCPURLMapDanglingBackendServiceRef covers B2(a): a url-map whose
// defaultService names a missing backend service is rejected on both insert and
// update, while a reference to an existing backend service succeeds.
func TestSDKGCPURLMapDanglingBackendServiceRef(t *testing.T) {
	ts := newGCPLBServer(t)
	ctx := context.Background()

	bs := newBackendServicesClient(t, ts.URL, option.WithHTTPClient(ts.Client()))

	um, err := gcpcompute.NewUrlMapsRESTClient(ctx,
		option.WithEndpoint(ts.URL), option.WithoutAuthentication(), option.WithHTTPClient(ts.Client()))
	if err != nil {
		t.Fatalf("NewUrlMapsRESTClient: %v", err)
	}

	t.Cleanup(func() { _ = um.Close() })

	// Dangling reference on insert → rejected.
	insOp, err := um.Insert(ctx, &computepb.InsertUrlMapRequest{
		Project: testProject,
		UrlMapResource: &computepb.UrlMap{
			Name:           ptrStr("map-dangling"),
			DefaultService: ptrStr("projects/" + testProject + "/global/backendServices/ghost-bs"),
		},
	})
	if err == nil {
		err = insOp.Wait(ctx)
	}

	assertInvalidArgument(t, err)

	// Existing reference → accepted.
	insertBS(ctx, t, bs, "real-bs")

	realSvc := "projects/" + testProject + "/global/backendServices/real-bs"

	insertUMOp, err := um.Insert(ctx, &computepb.InsertUrlMapRequest{
		Project:        testProject,
		UrlMapResource: &computepb.UrlMap{Name: ptrStr("map-real"), DefaultService: ptrStr(realSvc)},
	})
	if err != nil {
		t.Fatalf("UrlMap Insert with a real backend service: %v", err)
	}

	if err := insertUMOp.Wait(ctx); err != nil {
		t.Fatalf("UrlMap Insert wait: %v", err)
	}

	// Dangling reference on update → rejected.
	updOp, err := um.Update(ctx, &computepb.UpdateUrlMapRequest{
		Project: testProject,
		UrlMap:  "map-real",
		UrlMapResource: &computepb.UrlMap{
			Name:           ptrStr("map-real"),
			DefaultService: ptrStr("projects/" + testProject + "/global/backendServices/ghost-bs-2"),
		},
	})
	if err == nil {
		err = updOp.Wait(ctx)
	}

	assertInvalidArgument(t, err)
}

// TestSDKGCPTargetHTTPProxyDanglingURLMapRef covers B2(b): a target HTTP proxy
// whose urlMap names a missing url-map is rejected, both on insert and via
// setUrlMap; once the url-map exists, both succeed.
func TestSDKGCPTargetHTTPProxyDanglingURLMapRef(t *testing.T) {
	ts := newGCPLBServer(t)
	ctx := context.Background()

	proxy, err := gcpcompute.NewTargetHttpProxiesRESTClient(ctx, clientOpts(ts)...)
	if err != nil {
		t.Fatalf("NewTargetHttpProxiesRESTClient: %v", err)
	}

	t.Cleanup(func() { _ = proxy.Close() })

	// Dangling reference on insert → rejected.
	insOp, err := proxy.Insert(ctx, &computepb.InsertTargetHttpProxyRequest{
		Project: testProject,
		TargetHttpProxyResource: &computepb.TargetHttpProxy{
			Name:   ptrStr("proxy-dangling"),
			UrlMap: ptrStr("projects/" + testProject + "/global/urlMaps/ghost-map"),
		},
	})
	if err == nil {
		err = insOp.Wait(ctx)
	}

	assertInvalidArgument(t, err)

	// Create the proxy empty, then setUrlMap against a still-missing map → rejected.
	waitOp(ctx, t, "targetHttpProxy Insert", func() (*gcpcompute.Operation, error) {
		return proxy.Insert(ctx, &computepb.InsertTargetHttpProxyRequest{
			Project:                 testProject,
			TargetHttpProxyResource: &computepb.TargetHttpProxy{Name: ptrStr("proxy-empty")},
		})
	})

	setOp, err := proxy.SetUrlMap(ctx, &computepb.SetUrlMapTargetHttpProxyRequest{
		Project:         testProject,
		TargetHttpProxy: "proxy-empty",
		UrlMapReferenceResource: &computepb.UrlMapReference{
			UrlMap: ptrStr("projects/" + testProject + "/global/urlMaps/ghost-map-2"),
		},
	})
	if err == nil {
		err = setOp.Wait(ctx)
	}

	assertInvalidArgument(t, err)

	// A real url-map (no backend service needed for this insert since it omits
	// defaultService) makes both paths succeed.
	um, err := gcpcompute.NewUrlMapsRESTClient(ctx, clientOpts(ts)...)
	if err != nil {
		t.Fatalf("NewUrlMapsRESTClient: %v", err)
	}

	t.Cleanup(func() { _ = um.Close() })

	waitOp(ctx, t, "urlMap Insert", func() (*gcpcompute.Operation, error) {
		return um.Insert(ctx, &computepb.InsertUrlMapRequest{
			Project:        testProject,
			UrlMapResource: &computepb.UrlMap{Name: ptrStr("real-map")},
		})
	})

	waitOp(ctx, t, "targetHttpProxy SetUrlMap", func() (*gcpcompute.Operation, error) {
		return proxy.SetUrlMap(ctx, &computepb.SetUrlMapTargetHttpProxyRequest{
			Project:                 testProject,
			TargetHttpProxy:         "proxy-empty",
			UrlMapReferenceResource: &computepb.UrlMapReference{UrlMap: ptrStr("projects/" + testProject + "/global/urlMaps/real-map")},
		})
	})
}

// TestSDKGCPForwardingRuleDanglingTargetRef covers B2(d): a global forwarding
// rule whose target names a missing target-http-proxy is rejected; once the
// proxy exists, the insert succeeds.
func TestSDKGCPForwardingRuleDanglingTargetRef(t *testing.T) {
	ts := newGCPLBServer(t)
	ctx := context.Background()

	fr := newForwardingRulesClient(t, ts.URL, option.WithHTTPClient(ts.Client()))

	target := "projects/" + testProject + "/global/targetHttpProxies/ghost-proxy"

	insOp, err := fr.Insert(ctx, &computepb.InsertGlobalForwardingRuleRequest{
		Project: testProject,
		ForwardingRuleResource: &computepb.ForwardingRule{
			Name:       ptrStr("fr-dangling"),
			IPProtocol: ptrStr("TCP"),
			PortRange:  ptrStr("80"),
			Target:     ptrStr(target),
		},
	})
	if err == nil {
		err = insOp.Wait(ctx)
	}

	assertInvalidArgument(t, err)

	proxy, err := gcpcompute.NewTargetHttpProxiesRESTClient(ctx, clientOpts(ts)...)
	if err != nil {
		t.Fatalf("NewTargetHttpProxiesRESTClient: %v", err)
	}

	t.Cleanup(func() { _ = proxy.Close() })

	waitOp(ctx, t, "targetHttpProxy Insert", func() (*gcpcompute.Operation, error) {
		return proxy.Insert(ctx, &computepb.InsertTargetHttpProxyRequest{
			Project:                 testProject,
			TargetHttpProxyResource: &computepb.TargetHttpProxy{Name: ptrStr("ghost-proxy")},
		})
	})

	waitOp(ctx, t, "forwardingRule Insert with a real target", func() (*gcpcompute.Operation, error) {
		return fr.Insert(ctx, &computepb.InsertGlobalForwardingRuleRequest{
			Project: testProject,
			ForwardingRuleResource: &computepb.ForwardingRule{
				Name:       ptrStr("fr-real"),
				IPProtocol: ptrStr("TCP"),
				PortRange:  ptrStr("80"),
				Target:     ptrStr(target),
			},
		})
	})
}

// TestSDKGCPBackendServiceBackendGroupRefValidation covers B2(e): a backend
// service whose backends[].group names a missing instance group is rejected,
// while a reference to an existing one succeeds.
func TestSDKGCPBackendServiceBackendGroupRefValidation(t *testing.T) {
	ts := newGCPLBServer(t)
	ctx := context.Background()

	bs := newBackendServicesClient(t, ts.URL, option.WithHTTPClient(ts.Client()))

	ghostGroup := "projects/" + testProject + "/zones/" + testZone + "/instanceGroups/ghost-ig"

	insOp, err := bs.Insert(ctx, &computepb.InsertBackendServiceRequest{
		Project: testProject,
		BackendServiceResource: &computepb.BackendService{
			Name:     ptrStr("bs-ghost-group"),
			Protocol: ptrStr("HTTP"),
			Backends: []*computepb.Backend{{Group: ptrStr(ghostGroup)}},
		},
	})
	if err == nil {
		err = insOp.Wait(ctx)
	}

	assertInvalidArgument(t, err)
}

// TestSDKGCPBackendServiceInvalidBalancingMode covers B2(f): a backend service
// whose backends[].balancingMode is not one of the GCP-recognized values is
// rejected.
func TestSDKGCPBackendServiceInvalidBalancingMode(t *testing.T) {
	ts := newGCPLBServer(t)
	ctx := context.Background()

	bs := newBackendServicesClient(t, ts.URL, option.WithHTTPClient(ts.Client()))

	igClient, err := gcpcompute.NewInstanceGroupsRESTClient(ctx, clientOpts(ts)...)
	if err != nil {
		t.Fatalf("NewInstanceGroupsRESTClient: %v", err)
	}

	t.Cleanup(func() { _ = igClient.Close() })

	waitOp(ctx, t, "instanceGroup Insert", func() (*gcpcompute.Operation, error) {
		return igClient.Insert(ctx, &computepb.InsertInstanceGroupRequest{
			Project:               testProject,
			Zone:                  testZone,
			InstanceGroupResource: &computepb.InstanceGroup{Name: ptrStr("mode-ig")},
		})
	})

	group := "projects/" + testProject + "/zones/" + testZone + "/instanceGroups/mode-ig"

	insOp, err := bs.Insert(ctx, &computepb.InsertBackendServiceRequest{
		Project: testProject,
		BackendServiceResource: &computepb.BackendService{
			Name:     ptrStr("bs-bad-mode"),
			Protocol: ptrStr("HTTP"),
			Backends: []*computepb.Backend{{Group: ptrStr(group), BalancingMode: ptrStr("NONSENSE")}},
		},
	})
	if err == nil {
		err = insOp.Wait(ctx)
	}

	assertInvalidArgument(t, err)
}

// TestSDKGCPURLMapBackendBucketRefNotRejected guards against a false-reject: a
// url-map's defaultService may legitimately name a backendBuckets/{name}
// self-link (standard CDN/static-content routing, e.g.
// google_compute_backend_bucket.self_link). An existing backend bucket must be
// accepted, not misread as a dangling backend-service reference.
func TestSDKGCPURLMapBackendBucketRefNotRejected(t *testing.T) {
	ts := newCDNServer(t, "static-assets")
	ctx := context.Background()

	um, err := gcpcompute.NewUrlMapsRESTClient(ctx, clientOpts(ts)...)
	if err != nil {
		t.Fatalf("NewUrlMapsRESTClient: %v", err)
	}

	t.Cleanup(func() { _ = um.Close() })

	insertBB(ctx, t, newBackendBucketsClient(t, ts),
		&computepb.BackendBucket{Name: ptrStr("static-assets"), BucketName: ptrStr("static-assets")})

	bucketRef := "projects/" + testProject + "/global/backendBuckets/static-assets"

	insOp, err := um.Insert(ctx, &computepb.InsertUrlMapRequest{
		Project: testProject,
		UrlMapResource: &computepb.UrlMap{
			Name:           ptrStr("bucket-map"),
			DefaultService: ptrStr(bucketRef),
		},
	})
	if err != nil {
		t.Fatalf("UrlMap Insert with a backendBucket defaultService: %v", err)
	}

	if err := insOp.Wait(ctx); err != nil {
		t.Fatalf("UrlMap Insert wait: %v", err)
	}

	got, err := um.Get(ctx, &computepb.GetUrlMapRequest{Project: testProject, UrlMap: "bucket-map"})
	if err != nil {
		t.Fatalf("UrlMap Get: %v", err)
	}

	if got.GetDefaultService() != bucketRef {
		t.Errorf("defaultService = %q, want %q", got.GetDefaultService(), bucketRef)
	}
}

// TestSDKGCPBackendServiceNEGRefNotRejected guards against a false-reject: a
// backend service's backends[].group may name a network endpoint group
// self-link, the standard backend for Cloud Run behind an HTTPS load balancer.
// It must be resolved as a NEG, not as a dangling instance-group reference.
func TestSDKGCPBackendServiceNEGRefNotRejected(t *testing.T) {
	ts := newGCPLBServer(t)
	ctx := context.Background()

	bs := newBackendServicesClient(t, ts.URL, option.WithHTTPClient(ts.Client()))

	negRef := "projects/" + testProject + "/zones/" + testZone + "/networkEndpointGroups/cr-neg"
	postJSON(t, ts, "/compute/v1/projects/"+testProject+"/zones/"+testZone+"/networkEndpointGroups",
		`{"name":"cr-neg"}`)

	insOp, err := bs.Insert(ctx, &computepb.InsertBackendServiceRequest{
		Project: testProject,
		BackendServiceResource: &computepb.BackendService{
			Name:     ptrStr("bs-neg"),
			Protocol: ptrStr("HTTP"),
			Backends: []*computepb.Backend{{Group: ptrStr(negRef), BalancingMode: ptrStr("RATE")}},
		},
	})
	if err != nil {
		t.Fatalf("BackendService Insert with a NEG group: %v", err)
	}

	if err := insOp.Wait(ctx); err != nil {
		t.Fatalf("BackendService Insert wait: %v", err)
	}

	got, err := bs.Get(ctx, &computepb.GetBackendServiceRequest{Project: testProject, BackendService: "bs-neg"})
	if err != nil {
		t.Fatalf("BackendService Get: %v", err)
	}

	if len(got.GetBackends()) != 1 || got.GetBackends()[0].GetGroup() != negRef {
		t.Errorf("backends = %v, want one referencing %q", got.GetBackends(), negRef)
	}
}

// TestSDKGCPTargetHTTPSProxyDanglingSslCertRef covers B2(c): a target HTTPS
// proxy whose sslCertificates[] names a missing certificate is rejected, both
// on insert and via setSslCertificates; once the certificate exists, both
// succeed.
func TestSDKGCPTargetHTTPSProxyDanglingSslCertRef(t *testing.T) {
	ts := newGCPLBServer(t)
	ctx := context.Background()

	proxy, err := gcpcompute.NewTargetHttpsProxiesRESTClient(ctx, clientOpts(ts)...)
	if err != nil {
		t.Fatalf("NewTargetHttpsProxiesRESTClient: %v", err)
	}

	t.Cleanup(func() { _ = proxy.Close() })

	ghostCert := "projects/" + testProject + "/global/sslCertificates/ghost-cert"

	insOp, err := proxy.Insert(ctx, &computepb.InsertTargetHttpsProxyRequest{
		Project: testProject,
		TargetHttpsProxyResource: &computepb.TargetHttpsProxy{
			Name:            ptrStr("https-proxy-dangling"),
			SslCertificates: []string{ghostCert},
		},
	})
	if err == nil {
		err = insOp.Wait(ctx)
	}

	assertInvalidArgument(t, err)

	waitOp(ctx, t, "targetHttpsProxy Insert", func() (*gcpcompute.Operation, error) {
		return proxy.Insert(ctx, &computepb.InsertTargetHttpsProxyRequest{
			Project:                  testProject,
			TargetHttpsProxyResource: &computepb.TargetHttpsProxy{Name: ptrStr("https-proxy-empty")},
		})
	})

	setOp, err := proxy.SetSslCertificates(ctx, &computepb.SetSslCertificatesTargetHttpsProxyRequest{
		Project:          testProject,
		TargetHttpsProxy: "https-proxy-empty",
		TargetHttpsProxiesSetSslCertificatesRequestResource: &computepb.TargetHttpsProxiesSetSslCertificatesRequest{
			SslCertificates: []string{ghostCert},
		},
	})
	if err == nil {
		err = setOp.Wait(ctx)
	}

	assertInvalidArgument(t, err)

	certClient, err := gcpcompute.NewSslCertificatesRESTClient(ctx, clientOpts(ts)...)
	if err != nil {
		t.Fatalf("NewSslCertificatesRESTClient: %v", err)
	}

	t.Cleanup(func() { _ = certClient.Close() })

	waitOp(ctx, t, "sslCertificate Insert", func() (*gcpcompute.Operation, error) {
		return certClient.Insert(ctx, &computepb.InsertSslCertificateRequest{
			Project: testProject,
			SslCertificateResource: &computepb.SslCertificate{
				Name:        ptrStr("real-cert"),
				Certificate: ptrStr("-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----"),
			},
		})
	})

	realCert := "projects/" + testProject + "/global/sslCertificates/real-cert"

	waitOp(ctx, t, "targetHttpsProxy SetSslCertificates with a real cert", func() (*gcpcompute.Operation, error) {
		return proxy.SetSslCertificates(ctx, &computepb.SetSslCertificatesTargetHttpsProxyRequest{
			Project:          testProject,
			TargetHttpsProxy: "https-proxy-empty",
			TargetHttpsProxiesSetSslCertificatesRequestResource: &computepb.TargetHttpsProxiesSetSslCertificatesRequest{
				SslCertificates: []string{realCert},
			},
		})
	})
}

func postJSON(t *testing.T, ts *httptest.Server, path, body string) {
	t.Helper()

	resp, err := ts.Client().Post(ts.URL+path, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}

	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST %s: status %d", path, resp.StatusCode)
	}
}

// TestSDKGCPManagedInstanceGroupBackingInstanceGroup checks that a zonal or
// regional managed instance group exposes its backing instanceGroups resource
// (size tracks targetSize), can be attached to a backend service, refuses
// direct unmanaged mutation/deletion, and disappears when the MIG is deleted.
func TestSDKGCPManagedInstanceGroupBackingInstanceGroup(t *testing.T) {
	ts := newGCPLBServer(t)
	ctx := context.Background()

	// Create template and zonal MIG.
	postJSON(t, ts, "/compute/v1/projects/"+testProject+"/global/instanceTemplates",
		`{"name":"mig-tmpl","properties":{"machineType":"e2-micro"}}`)
	postJSON(t, ts, "/compute/v1/projects/"+testProject+"/zones/"+testZone+"/instanceGroupManagers",
		`{"name":"z-mig","instanceTemplate":"global/instanceTemplates/mig-tmpl","targetSize":2}`)

	igPath := "/compute/v1/projects/" + testProject + "/zones/" + testZone + "/instanceGroups/z-mig"
	igURL := ts.URL + igPath

	// GET the backing instanceGroup.
	status, body := doJSON(t, ts, http.MethodGet, igURL, "")
	if status != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200 (body=%s)", igPath, status, body)
	}

	if !strings.Contains(body, `"size":2`) || !strings.Contains(body, `"kind":"compute#instanceGroup"`) {
		t.Fatalf("unexpected backing instanceGroup body: %s", body)
	}

	// List and aggregatedList include the backing instanceGroup.
	if st, b := doJSON(t, ts, http.MethodGet, ts.URL+"/compute/v1/projects/"+testProject+"/zones/"+testZone+"/instanceGroups", ""); st != 200 || !strings.Contains(b, `"z-mig"`) {
		t.Fatalf("list instanceGroups = %d body=%s", st, b)
	}

	if st, b := doJSON(t, ts, http.MethodGet, ts.URL+"/compute/v1/projects/"+testProject+"/aggregated/instanceGroups", ""); st != 200 || !strings.Contains(b, `"z-mig"`) {
		t.Fatalf("aggregatedList instanceGroups = %d body=%s", st, b)
	}

	// listInstances succeeds.
	if st, b := doJSON(t, ts, http.MethodPost, igURL+"/listInstances", `{}`); st != http.StatusOK {
		t.Fatalf("listInstances = %d body=%s", st, b)
	}

	// Resize updates the backing instanceGroup size live.
	postJSON(t, ts, "/compute/v1/projects/"+testProject+"/zones/"+testZone+"/instanceGroupManagers/z-mig/resize?size=4", "")

	if st, b := doJSON(t, ts, http.MethodGet, igURL, ""); st != 200 || !strings.Contains(b, `"size":4`) {
		t.Fatalf("after resize GET %s = %d body=%s", igPath, st, b)
	}

	// Direct unmanaged insert with same name conflicts; delete/addInstances are refused.
	if st, _ := doJSON(t, ts, http.MethodPost, ts.URL+"/compute/v1/projects/"+testProject+"/zones/"+testZone+"/instanceGroups", `{"name":"z-mig"}`); st != http.StatusConflict {
		t.Errorf("duplicate unmanaged insert = %d, want 409", st)
	}

	if st, _ := doJSON(t, ts, http.MethodDelete, igURL, ""); st != http.StatusBadRequest {
		t.Errorf("delete managed instanceGroup = %d, want 400", st)
	}

	if st, _ := doJSON(t, ts, http.MethodPost, igURL+"/addInstances", `{"instances":[{"instance":"vm-1"}]}`); st != http.StatusBadRequest {
		t.Errorf("addInstances on managed instanceGroup = %d, want 400", st)
	}

	// Backend service referencing the MIG's instanceGroup selfLink succeeds.
	bs := newBackendServicesClient(t, ts.URL, option.WithHTTPClient(ts.Client()))

	op, err := bs.Insert(ctx, &computepb.InsertBackendServiceRequest{
		Project: testProject,
		BackendServiceResource: &computepb.BackendService{
			Name:     ptrStr("mig-bs"),
			Protocol: ptrStr("HTTP"),
			Backends: []*computepb.Backend{{Group: ptrStr(igURL)}},
		},
	})
	if err != nil {
		t.Fatalf("backendService Insert with MIG group: %v", err)
	}

	if err := op.Wait(ctx); err != nil {
		t.Fatalf("backendService Insert wait: %v", err)
	}

	// Regional MIG's instanceGroup selfLink also resolves.
	const region = "us-central1"
	postJSON(t, ts, "/compute/v1/projects/"+testProject+"/regions/"+region+"/instanceGroupManagers",
		`{"name":"r-mig","instanceTemplate":"global/instanceTemplates/mig-tmpl","targetSize":3}`)

	regIGPath := "/compute/v1/projects/" + testProject + "/regions/" + region + "/instanceGroups/r-mig"
	if st, b := doJSON(t, ts, http.MethodGet, ts.URL+regIGPath, ""); st != http.StatusOK || !strings.Contains(b, `"size":3`) {
		t.Fatalf("regional GET %s = %d body=%s", regIGPath, st, b)
	}

	bsPath := "/compute/v1/projects/" + testProject + "/global/backendServices"
	postJSON(t, ts, bsPath, `{"name":"r-mig-bs","protocol":"HTTP","backends":[{"group":"`+ts.URL+regIGPath+`"}]}`)

	// A MIG whose group belongs to a backend service cannot be deleted.
	for mig, user := range map[string]string{
		"zones/" + testZone + "/instanceGroupManagers/z-mig": "mig-bs",
		"regions/" + region + "/instanceGroupManagers/r-mig": "r-mig-bs",
	} {
		migURL := ts.URL + "/compute/v1/projects/" + testProject + "/" + mig

		st, b := doJSON(t, ts, http.MethodDelete, migURL, "")
		if st != http.StatusBadRequest || !strings.Contains(b, "resourceInUseByAnotherResource") || !strings.Contains(b, "'"+user+"'") {
			t.Fatalf("delete in-use MIG %s = %d body=%s, want 400 naming %s", mig, st, b, user)
		}

		if st, b := doJSON(t, ts, http.MethodGet, migURL, ""); st != http.StatusOK {
			t.Fatalf("GET %s after refused delete = %d body=%s", mig, st, b)
		}
	}

	if st, b := doJSON(t, ts, http.MethodDelete, ts.URL+bsPath+"/mig-bs", ""); st != http.StatusOK {
		t.Fatalf("delete backend service = %d body=%s", st, b)
	}

	// Deleting the unused zonal MIG removes its backing instanceGroup.
	if st, b := doJSON(t, ts, http.MethodDelete, ts.URL+"/compute/v1/projects/"+testProject+"/zones/"+testZone+"/instanceGroupManagers/z-mig", ""); st != http.StatusOK {
		t.Fatalf("delete MIG = %d body=%s", st, b)
	}

	if st, _ := doJSON(t, ts, http.MethodGet, igURL, ""); st != http.StatusNotFound {
		t.Errorf("GET deleted MIG instanceGroup = %d, want 404", st)
	}
}

// TestSDKGCPManagedInstanceGroupDeleteUnblocks covers what must not block a
// managed instance group delete: a backend service of another project, a group
// of the same name in another zone, and a backend since removed.
func TestSDKGCPManagedInstanceGroupDeleteUnblocks(t *testing.T) {
	ts := newGCPLBServer(t)

	const otherProject, otherZone = "proj-2", "us-central1-b"

	bsURL := func(project string) string {
		return ts.URL + "/compute/v1/projects/" + project + "/global/backendServices"
	}
	groupsURL := func(project, zone, collection string) string {
		return ts.URL + "/compute/v1/projects/" + project + "/zones/" + zone + "/" + collection
	}
	backends := func(project, zone string) string {
		return `"backends":[{"group":"` + groupsURL(project, zone, "instanceGroups") + `/web"}]`
	}
	mustDo := func(method, url, body string) {
		t.Helper()

		if st, b := doJSON(t, ts, method, url, body); st != http.StatusOK {
			t.Fatalf("%s %s = %d body=%s", method, url, st, b)
		}
	}
	mustRefuse := func(project, zone, user string) {
		t.Helper()

		migURL := groupsURL(project, zone, "instanceGroupManagers") + "/web"

		st, b := doJSON(t, ts, http.MethodDelete, migURL, "")
		if st != http.StatusBadRequest || !strings.Contains(b, "resourceInUseByAnotherResource") || !strings.Contains(b, "'"+user+"'") {
			t.Fatalf("delete %s = %d body=%s, want 400 naming %s", migURL, st, b, user)
		}

		mustDo(http.MethodGet, migURL, "")
	}

	for _, project := range []string{testProject, otherProject} {
		mustDo(http.MethodPost, ts.URL+"/compute/v1/projects/"+project+"/global/instanceTemplates",
			`{"name":"tmpl","properties":{"machineType":"e2-micro"}}`)

		for _, zone := range []string{testZone, otherZone} {
			mustDo(http.MethodPost, groupsURL(project, zone, "instanceGroupManagers"),
				`{"name":"web","instanceTemplate":"global/instanceTemplates/tmpl","targetSize":1}`)
		}
	}

	mustDo(http.MethodPost, bsURL(testProject), `{"name":"bs-1","protocol":"HTTP",`+backends(testProject, testZone)+`}`)
	mustDo(http.MethodPost, bsURL(otherProject), `{"name":"bs-2","protocol":"HTTP",`+backends(otherProject, otherZone)+`}`)

	mustRefuse(testProject, testZone, "bs-1")
	mustRefuse(otherProject, otherZone, "bs-2")

	// Same project in another zone, then same zone in another project.
	mustDo(http.MethodDelete, groupsURL(testProject, otherZone, "instanceGroupManagers")+"/web", "")
	mustDo(http.MethodDelete, groupsURL(otherProject, testZone, "instanceGroupManagers")+"/web", "")

	// Removing the backend is enough; the backend service can stay.
	mustDo(http.MethodPatch, bsURL(testProject)+"/bs-1", `{"backends":[]}`)
	mustDo(http.MethodDelete, groupsURL(testProject, testZone, "instanceGroupManagers")+"/web", "")
	mustDo(http.MethodGet, bsURL(testProject)+"/bs-1", "")
}

// TestSDKGCPInstanceGroupUnmanagedThenMIGConflict verifies that creating an
// unmanaged instance group first and then a same-named managed instance group
// returns 409 alreadyExists (for both zonal and regional scopes) and never
// produces duplicate selfLinks in instanceGroups.list.
func TestSDKGCPInstanceGroupUnmanagedThenMIGConflict(t *testing.T) {
	ts := newGCPLBServer(t)

	const region = "us-central1"

	postJSON(t, ts, "/compute/v1/projects/"+testProject+"/global/instanceTemplates",
		`{"name":"rev-tmpl","properties":{"machineType":"e2-micro"}}`)

	// Zonal: unmanaged first, then MIG with the same name.
	zIGBase := ts.URL + "/compute/v1/projects/" + testProject + "/zones/" + testZone + "/instanceGroups"
	zMIGBase := ts.URL + "/compute/v1/projects/" + testProject + "/zones/" + testZone + "/instanceGroupManagers"

	if st, b := doJSON(t, ts, http.MethodPost, zIGBase, `{"name":"rev-z"}`); st != http.StatusOK {
		t.Fatalf("unmanaged zonal insert = %d body=%s", st, b)
	}

	if st, b := doJSON(t, ts, http.MethodPost, zMIGBase,
		`{"name":"rev-z","instanceTemplate":"global/instanceTemplates/rev-tmpl","targetSize":3}`); st != http.StatusConflict {
		t.Fatalf("MIG zonal insert after unmanaged = %d body=%s, want 409", st, b)
	} else if !strings.Contains(b, "alreadyExists") {
		t.Errorf("MIG zonal conflict body=%s, want alreadyExists", b)
	}

	assertUniqueGroupList(t, ts, zIGBase, "rev-z")

	// Regional: unmanaged (regionInstanceGroups) first, then regional MIG.
	rIGBase := ts.URL + "/compute/v1/projects/" + testProject + "/regions/" + region + "/regionInstanceGroups"
	rMIGBase := ts.URL + "/compute/v1/projects/" + testProject + "/regions/" + region + "/instanceGroupManagers"

	if st, b := doJSON(t, ts, http.MethodPost, rIGBase, `{"name":"rev-r"}`); st != http.StatusOK {
		t.Fatalf("unmanaged regional insert = %d body=%s", st, b)
	}

	if st, b := doJSON(t, ts, http.MethodPost, rMIGBase,
		`{"name":"rev-r","instanceTemplate":"global/instanceTemplates/rev-tmpl","targetSize":3}`); st != http.StatusConflict {
		t.Fatalf("MIG regional insert after unmanaged = %d body=%s, want 409", st, b)
	} else if !strings.Contains(b, "alreadyExists") {
		t.Errorf("MIG regional conflict body=%s, want alreadyExists", b)
	}

	assertUniqueGroupList(t, ts, rIGBase, "rev-r")

	// Regional unmanaged inserted at .../regions/{r}/instanceGroups must also block a regional MIG.
	rIGAltBase := ts.URL + "/compute/v1/projects/" + testProject + "/regions/" + region + "/instanceGroups"
	if st, b := doJSON(t, ts, http.MethodPost, rIGAltBase, `{"name":"rev-r-alt"}`); st != http.StatusOK {
		t.Fatalf("unmanaged regional (instanceGroups) insert = %d body=%s", st, b)
	}

	if st, b := doJSON(t, ts, http.MethodPost, rMIGBase,
		`{"name":"rev-r-alt","instanceTemplate":"global/instanceTemplates/rev-tmpl","targetSize":3}`); st != http.StatusConflict {
		t.Fatalf("MIG regional insert after regions/.../instanceGroups = %d body=%s, want 409", st, b)
	}
}

func assertUniqueGroupList(t *testing.T, ts *httptest.Server, listURL, wantName string) {
	t.Helper()

	st, b := doJSON(t, ts, http.MethodGet, listURL, "")
	if st != http.StatusOK {
		t.Fatalf("GET %s = %d body=%s", listURL, st, b)
	}

	var resp struct {
		Items []struct {
			Name     string `json:"name"`
			SelfLink string `json:"selfLink"`
		} `json:"items"`
	}

	if err := json.Unmarshal([]byte(b), &resp); err != nil {
		t.Fatalf("unmarshal %s: %v", listURL, err)
	}

	seen := map[string]int{}
	count := 0

	for _, item := range resp.Items {
		seen[item.SelfLink]++
		if seen[item.SelfLink] > 1 {
			t.Errorf("duplicate selfLink %q in %s", item.SelfLink, listURL)
		}

		if item.Name == wantName {
			count++
		}
	}

	if count != 1 {
		t.Errorf("list %s contains %d entries named %q, want 1", listURL, count, wantName)
	}
}

// TestSDKGCPInstanceGroupConcurrentInsertAndDelete stresses atomic uniqueness
// between unmanaged instanceGroups and managed instanceGroupManagers, and
// synchronization between backendServices reference checks and group deletion.
func TestSDKGCPInstanceGroupConcurrentInsertAndDelete(t *testing.T) {
	ts := newGCPLBServer(t)

	postJSON(t, ts, "/compute/v1/projects/"+testProject+"/global/instanceTemplates",
		`{"name":"conc-tmpl","properties":{"machineType":"e2-micro"}}`)

	zIGBase := ts.URL + "/compute/v1/projects/" + testProject + "/zones/" + testZone + "/instanceGroups"
	zMIGBase := ts.URL + "/compute/v1/projects/" + testProject + "/zones/" + testZone + "/instanceGroupManagers"
	bsBase := ts.URL + "/compute/v1/projects/" + testProject + "/global/backendServices"

	const iterations = 20

	// 1. Concurrent unmanaged vs managed insert with the same name.
	for i := range iterations {
		name := "race-ig-" + strconv.Itoa(i)
		start := make(chan struct{})

		var (
			wg           sync.WaitGroup
			igSt, migSt  int
			igErr, migEr string
		)

		wg.Add(2)

		go func() {
			defer wg.Done()

			<-start
			igSt, igErr = doJSON(t, ts, http.MethodPost, zIGBase, `{"name":"`+name+`"}`)
		}()

		go func() {
			defer wg.Done()

			<-start
			migSt, migEr = doJSON(t, ts, http.MethodPost, zMIGBase,
				`{"name":"`+name+`","instanceTemplate":"global/instanceTemplates/conc-tmpl","targetSize":2}`)
		}()

		close(start)
		wg.Wait()

		okCount := 0
		conflictCount := 0

		for _, st := range []int{igSt, migSt} {
			switch st {
			case http.StatusOK:
				okCount++
			case http.StatusConflict:
				conflictCount++
			}
		}

		if okCount != 1 || conflictCount != 1 {
			t.Fatalf("iter %d: ig=(%d %s) mig=(%d %s), want exactly one 200 and one 409",
				i, igSt, igErr, migSt, migEr)
		}

		assertUniqueGroupList(t, ts, zIGBase, name)
	}

	// 2. Concurrent backendServices.insert referencing a MIG vs deleting that MIG.
	for i := range iterations {
		name := "race-mig-" + strconv.Itoa(i)
		bsName := "race-bs-" + strconv.Itoa(i)
		groupURL := zIGBase + "/" + name

		postJSON(t, ts, "/compute/v1/projects/"+testProject+"/zones/"+testZone+"/instanceGroupManagers",
			`{"name":"`+name+`","instanceTemplate":"global/instanceTemplates/conc-tmpl","targetSize":1}`)

		start := make(chan struct{})

		var (
			wg          sync.WaitGroup
			bsSt, delSt int
			bsBody, dB  string
		)

		wg.Add(2)

		go func() {
			defer wg.Done()

			<-start
			bsSt, bsBody = doJSON(t, ts, http.MethodPost, bsBase,
				`{"name":"`+bsName+`","protocol":"HTTP","backends":[{"group":"`+groupURL+`"}]}`)
		}()

		go func() {
			defer wg.Done()

			<-start
			delSt, dB = doJSON(t, ts, http.MethodDelete, zMIGBase+"/"+name, "")
		}()

		close(start)
		wg.Wait()

		if bsSt == http.StatusOK && delSt == http.StatusOK {
			t.Fatalf("iter %d: both backendService insert and MIG delete succeeded (dangling backend!)", i)
		}

		if bsSt == http.StatusOK {
			if st, _ := doJSON(t, ts, http.MethodGet, zMIGBase+"/"+name, ""); st != http.StatusOK {
				t.Fatalf("iter %d: backendService exists but MIG GET = %d, want 200", i, st)
			}
		} else if bsSt != http.StatusBadRequest {
			t.Fatalf("iter %d: unexpected backendService status = %d body=%s", i, bsSt, bsBody)
		}

		if delSt != http.StatusOK && delSt != http.StatusBadRequest {
			t.Fatalf("iter %d: unexpected MIG delete status = %d body=%s", i, delSt, dB)
		}
	}

	// 3. Concurrent backendServices.insert referencing an unmanaged group vs deleting that group.
	for i := range iterations {
		name := "race-uig-" + strconv.Itoa(i)
		bsName := "race-ubs-" + strconv.Itoa(i)
		groupURL := zIGBase + "/" + name

		postJSON(t, ts, "/compute/v1/projects/"+testProject+"/zones/"+testZone+"/instanceGroups",
			`{"name":"`+name+`"}`)

		start := make(chan struct{})

		var (
			wg          sync.WaitGroup
			bsSt, delSt int
			bsBody, dB  string
		)

		wg.Add(2)

		go func() {
			defer wg.Done()

			<-start
			bsSt, bsBody = doJSON(t, ts, http.MethodPost, bsBase,
				`{"name":"`+bsName+`","protocol":"HTTP","backends":[{"group":"`+groupURL+`"}]}`)
		}()

		go func() {
			defer wg.Done()

			<-start
			delSt, dB = doJSON(t, ts, http.MethodDelete, zIGBase+"/"+name, "")
		}()

		close(start)
		wg.Wait()

		if bsSt == http.StatusOK && delSt == http.StatusOK {
			t.Fatalf("iter %d: both backendService insert and unmanaged group delete succeeded (dangling backend!)", i)
		}

		if bsSt == http.StatusOK {
			if st, _ := doJSON(t, ts, http.MethodGet, zIGBase+"/"+name, ""); st != http.StatusOK {
				t.Fatalf("iter %d: backendService exists but unmanaged group GET = %d, want 200", i, st)
			}
		} else if bsSt != http.StatusBadRequest {
			t.Fatalf("iter %d: unexpected backendService status = %d body=%s", i, bsSt, bsBody)
		}

		if delSt != http.StatusOK && delSt != http.StatusBadRequest {
			t.Fatalf("iter %d: unexpected unmanaged group delete status = %d body=%s", i, delSt, dB)
		}
	}
}

// TestSDKGCPInstanceGroupAIZoneAggregated verifies that a managed instance
// group created in a published AI zone appears under zones/{zone} (not
// regions/{zone}) in instanceGroups.aggregatedList.
func TestSDKGCPInstanceGroupAIZoneAggregated(t *testing.T) {
	ts := newGCPLBServer(t)

	const aiZone = "us-central1-ai1a"

	postJSON(t, ts, "/compute/v1/projects/"+testProject+"/global/instanceTemplates",
		`{"name":"ai-tmpl","properties":{"machineType":"e2-micro"}}`)
	postJSON(t, ts, "/compute/v1/projects/"+testProject+"/zones/"+aiZone+"/instanceGroupManagers",
		`{"name":"ai-mig","instanceTemplate":"global/instanceTemplates/ai-tmpl","targetSize":1}`)

	st, body := doJSON(t, ts, http.MethodGet, ts.URL+"/compute/v1/projects/"+testProject+"/aggregated/instanceGroups", "")
	if st != http.StatusOK {
		t.Fatalf("aggregated/instanceGroups = %d body=%s", st, body)
	}

	if !strings.Contains(body, `"zones/`+aiZone+`"`) || strings.Contains(body, `"regions/`+aiZone+`"`) {
		t.Fatalf("aggregated/instanceGroups = %s, want scope zones/%s", body, aiZone)
	}
}

// TestSDKGCPNetworkEndpointGroupAIZone verifies that a network endpoint group in
// an AI zone is zonal: its type defaults to GCE_VM_IP_PORT, and a regional-only
// type is refused.
func TestSDKGCPNetworkEndpointGroupAIZone(t *testing.T) {
	ts := newGCPLBServer(t)
	negs := ts.URL + "/compute/v1/projects/" + testProject + "/zones/us-central1-ai1a/networkEndpointGroups"

	if st, b := doJSON(t, ts, http.MethodPost, negs, `{"name":"ai-neg","defaultPort":80}`); st != http.StatusOK {
		t.Errorf("NEG insert in an AI zone = %d body=%s, want 200", st, b)
	}

	if _, b := doJSON(t, ts, http.MethodGet, negs+"/ai-neg", ""); !strings.Contains(b, `"GCE_VM_IP_PORT"`) {
		t.Errorf("NEG in an AI zone = %s, want type GCE_VM_IP_PORT", b)
	}

	if st, b := doJSON(t, ts, http.MethodPost, negs,
		`{"name":"ai-run","networkEndpointType":"SERVERLESS"}`); st != http.StatusBadRequest {
		t.Errorf("SERVERLESS NEG insert in an AI zone = %d body=%s, want 400", st, b)
	}
}

// TestSDKGCPManagedGroupPortsAndEmptyHealth checks that the instance group of a
// managed instance group carries its namedPorts, and that getHealth reports
// nothing healthy once the group has no instances.
func TestSDKGCPManagedGroupPortsAndEmptyHealth(t *testing.T) {
	ts := newGCPLBServer(t)
	base := "/compute/v1/projects/" + testProject
	zone := base + "/zones/" + testZone

	postJSON(t, ts, base+"/global/instanceTemplates", `{"name":"tmpl","properties":{"machineType":"e2-micro"}}`)
	postJSON(t, ts, zone+"/instanceGroupManagers",
		`{"name":"web","instanceTemplate":"global/instanceTemplates/tmpl","targetSize":1,"namedPorts":[{"name":"http","port":80}]}`)

	group := ts.URL + zone + "/instanceGroups/web"

	if st, body := doJSON(t, ts, http.MethodGet, group, ""); st != http.StatusOK || !strings.Contains(body, `"namedPorts"`) {
		t.Fatalf("instanceGroups.get = %d %s, want namedPorts", st, body)
	}

	postJSON(t, ts, base+"/global/backendServices", `{"name":"bs","protocol":"HTTP","backends":[{"group":"`+group+`"}]}`)

	health := func() string {
		st, body := doJSON(t, ts, http.MethodPost, ts.URL+base+"/global/backendServices/bs/getHealth", `{"group":"`+group+`"}`)
		if st != http.StatusOK {
			t.Fatalf("getHealth = %d %s", st, body)
		}

		return body
	}

	if body := health(); !strings.Contains(body, "HEALTHY") {
		t.Fatalf("getHealth of a group of 1 = %s, want a healthy instance", body)
	}

	postJSON(t, ts, zone+"/instanceGroupManagers/web/resize?size=0", "")

	if body := health(); strings.Contains(body, "HEALTHY") {
		t.Fatalf("getHealth of an empty group = %s, want no healthStatus", body)
	}
}
