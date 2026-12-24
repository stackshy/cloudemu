package loadbalancer_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	gcpcompute "cloud.google.com/go/compute/apiv1"
	computepb "cloud.google.com/go/compute/apiv1/computepb"
	"google.golang.org/api/option"
)

const base = "/compute/v1/projects/" + testProject

// call sends a REST request and returns the status and decoded body.
func call(t *testing.T, ts *httptest.Server, method, path, body string) (int, map[string]any) {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), method, ts.URL+base+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}

	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)

	return resp.StatusCode, out
}

func must(t *testing.T, ts *httptest.Server, method, path, body string) map[string]any {
	t.Helper()

	code, out := call(t, ts, method, path, body)
	if code != http.StatusOK {
		t.Fatalf("%s %s: %d %v", method, path, code, out)
	}

	return out
}

func wantStatus(t *testing.T, ts *httptest.Server, method, path, body string, want int) {
	t.Helper()

	if code, out := call(t, ts, method, path, body); code != want {
		t.Errorf("%s %s %s: status %d, want %d (%v)", method, path, body, code, want, out)
	}
}

func TestSDKGCPBackendServiceExtraFieldsRoundTripPatchAndUpdate(t *testing.T) {
	ts := newGCPLBServer(t)
	ctx := context.Background()

	client, err := gcpcompute.NewBackendServicesRESTClient(ctx, option.WithEndpoint(ts.URL),
		option.WithoutAuthentication(), option.WithHTTPClient(ts.Client()))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = client.Close() })

	op, err := client.Insert(ctx, &computepb.InsertBackendServiceRequest{
		Project: testProject,
		BackendServiceResource: &computepb.BackendService{
			Name:                  ptrStr("bs"),
			LogConfig:             &computepb.BackendServiceLogConfig{Enable: ptrBool(true)},
			LocalityLbPolicy:      ptrStr("RING_HASH"),
			CustomRequestHeaders:  []string{"X-A: b"},
			CustomResponseHeaders: []string{"X-C: d"},
			CompressionMode:       ptrStr("AUTOMATIC"),
			OutlierDetection:      &computepb.OutlierDetection{ConsecutiveErrors: ptrI32(7)},
			CircuitBreakers:       &computepb.CircuitBreakers{MaxConnections: ptrI32(9)},
			ConsistentHash:        &computepb.ConsistentHashLoadBalancerSettings{HttpHeaderName: ptrStr("h")},
			Iap:                   &computepb.BackendServiceIAP{Enabled: ptrBool(false)},
			AffinityCookieTtlSec:  ptrI32(30),
		},
	})
	if err != nil {
		t.Fatalf("Insert: %v", err)
	}

	if err := op.Wait(ctx); err != nil {
		t.Fatal(err)
	}

	get := func() *computepb.BackendService {
		got, err := client.Get(ctx, &computepb.GetBackendServiceRequest{Project: testProject, BackendService: "bs"})
		if err != nil {
			t.Fatalf("Get: %v", err)
		}

		return got
	}

	got := get()
	if !got.GetLogConfig().GetEnable() || got.GetLocalityLbPolicy() != "RING_HASH" || got.GetCompressionMode() != "AUTOMATIC" ||
		got.GetOutlierDetection().GetConsecutiveErrors() != 7 || got.GetCircuitBreakers().GetMaxConnections() != 9 ||
		got.GetConsistentHash().GetHttpHeaderName() != "h" || got.GetIap() == nil || got.GetAffinityCookieTtlSec() != 30 ||
		len(got.GetCustomRequestHeaders()) != 1 || len(got.GetCustomResponseHeaders()) != 1 {
		t.Fatalf("fields dropped: %v", got)
	}

	// PATCH keeps what it does not send and clears what it sends empty.
	must(t, ts, http.MethodPatch, "/global/backendServices/bs",
		`{"logConfig":{"sampleRate":0.5},"customRequestHeaders":[]}`)

	got = get()
	if !got.GetLogConfig().GetEnable() || got.GetLogConfig().GetSampleRate() != 0.5 ||
		len(got.GetCustomRequestHeaders()) != 0 || got.GetLocalityLbPolicy() != "RING_HASH" {
		t.Fatalf("after patch: %v", got)
	}

	// PUT replaces, and needs the current fingerprint.
	wantStatus(t, ts, http.MethodPut, "/global/backendServices/bs", `{"name":"bs"}`, http.StatusPreconditionFailed)

	put := must(t, ts, http.MethodPut, "/global/backendServices/bs",
		`{"name":"bs","protocol":"HTTPS","timeoutSec":10,"fingerprint":"`+got.GetFingerprint()+`"}`)
	if put["operationType"] != "update" {
		t.Errorf("PUT op type = %v", put["operationType"])
	}

	got = get()
	if got.GetLogConfig() != nil || got.GetLocalityLbPolicy() != "" || got.GetProtocol() != "HTTPS" || got.GetTimeoutSec() != 10 {
		t.Fatalf("after update: %v", got)
	}
}

func TestSDKGCPSecurityPolicyRulesAndAttach(t *testing.T) {
	ts := newGCPLBServer(t)
	ctx := context.Background()

	client, err := gcpcompute.NewSecurityPoliciesRESTClient(ctx, option.WithEndpoint(ts.URL),
		option.WithoutAuthentication(), option.WithHTTPClient(ts.Client()))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = client.Close() })

	op, err := client.Insert(ctx, &computepb.InsertSecurityPolicyRequest{
		Project: testProject, SecurityPolicyResource: &computepb.SecurityPolicy{Name: ptrStr("armor")},
	})
	if err != nil {
		t.Fatalf("Insert: %v", err)
	}

	if err := op.Wait(ctx); err != nil {
		t.Fatal(err)
	}

	rule := `{"priority":100,"action":"deny(403)","match":{"versionedExpr":"SRC_IPS_V1","config":{"srcIpRanges":["10.0.0.0/8"]}}}`
	must(t, ts, http.MethodPost, "/global/securityPolicies/armor/addRule", rule)
	wantStatus(t, ts, http.MethodPost, "/global/securityPolicies/armor/addRule", rule, http.StatusBadRequest)
	must(t, ts, http.MethodPost, "/global/securityPolicies/armor/patchRule?priority=100", `{"action":"allow"}`)

	got, err := client.GetRule(ctx, &computepb.GetRuleSecurityPolicyRequest{
		Project: testProject, SecurityPolicy: "armor", Priority: ptrI32(100),
	})
	if err != nil || got.GetAction() != "allow" {
		t.Fatalf("GetRule: %v %v", got, err)
	}

	wantStatus(t, ts, http.MethodPost, "/global/securityPolicies/armor/removeRule?priority=2147483647", "", http.StatusBadRequest)
	must(t, ts, http.MethodPost, "/global/securityPolicies/armor/removeRule?priority=100", "")

	policy, err := client.Get(ctx, &computepb.GetSecurityPolicyRequest{Project: testProject, SecurityPolicy: "armor"})
	if err != nil || len(policy.GetRules()) != 1 || policy.GetFingerprint() == "" {
		t.Fatalf("Get: %v %v", policy, err)
	}

	wantStatus(t, ts, http.MethodPatch, "/global/securityPolicies/armor", `{"fingerprint":"stale"}`, http.StatusPreconditionFailed)

	must(t, ts, http.MethodPost, "/global/backendServices", `{"name":"bs"}`)

	ref := `{"securityPolicy":"` + "projects/" + testProject + `/global/securityPolicies/armor"}`
	wantStatus(t, ts, http.MethodPost, "/global/backendServices/bs/setEdgeSecurityPolicy", ref, http.StatusBadRequest)
	must(t, ts, http.MethodPost, "/global/backendServices/bs/setSecurityPolicy", ref)

	if bs := must(t, ts, http.MethodGet, "/global/backendServices/bs", ""); bs["securityPolicy"] == nil {
		t.Errorf("securityPolicy not reported: %v", bs)
	}

	wantStatus(t, ts, http.MethodDelete, "/global/securityPolicies/armor", "", http.StatusBadRequest)
	must(t, ts, http.MethodPost, "/global/backendServices/bs/setSecurityPolicy", `{}`)
	must(t, ts, http.MethodDelete, "/global/securityPolicies/armor", "")
}

func TestSDKGCPNetworkEndpointGroups(t *testing.T) {
	ts := newGCPLBServer(t)
	ctx := context.Background()

	client, err := gcpcompute.NewNetworkEndpointGroupsRESTClient(ctx, option.WithEndpoint(ts.URL),
		option.WithoutAuthentication(), option.WithHTTPClient(ts.Client()))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = client.Close() })

	must(t, ts, http.MethodPost, "/zones/"+testZone+"/networkEndpointGroups", `{"name":"neg","defaultPort":80}`)

	op, err := client.AttachNetworkEndpoints(ctx, &computepb.AttachNetworkEndpointsNetworkEndpointGroupRequest{
		Project: testProject, Zone: testZone, NetworkEndpointGroup: "neg",
		NetworkEndpointGroupsAttachEndpointsRequestResource: &computepb.NetworkEndpointGroupsAttachEndpointsRequest{
			NetworkEndpoints: []*computepb.NetworkEndpoint{{IpAddress: ptrStr("10.0.0.2")}},
		},
	})
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}

	if err := op.Wait(ctx); err != nil {
		t.Fatal(err)
	}

	neg, err := client.Get(ctx, &computepb.GetNetworkEndpointGroupRequest{
		Project: testProject, Zone: testZone, NetworkEndpointGroup: "neg",
	})
	if err != nil || neg.GetSize() != 1 || neg.GetNetworkEndpointType() != "GCE_VM_IP_PORT" {
		t.Fatalf("Get: %v %v", neg, err)
	}

	list := must(t, ts, http.MethodPost, "/zones/"+testZone+"/networkEndpointGroups/neg/listNetworkEndpoints", "{}")
	if items, _ := list["items"].([]any); len(items) != 1 {
		t.Errorf("endpoints = %v", list)
	}

	must(t, ts, http.MethodPost, "/zones/"+testZone+"/networkEndpointGroups/neg/detachNetworkEndpoints",
		`{"networkEndpoints":[{"ipAddress":"10.0.0.2","port":80}]}`)

	regional := "/regions/" + testRegion + "/networkEndpointGroups"
	wantStatus(t, ts, http.MethodPost, regional, `{"name":"run","networkEndpointType":"SERVERLESS"}`, http.StatusBadRequest)
	must(t, ts, http.MethodPost, regional, `{"name":"run","networkEndpointType":"SERVERLESS","cloudRun":{"service":"s"}}`)
	must(t, ts, http.MethodPost, "/global/networkEndpointGroups", `{"name":"inet","networkEndpointType":"INTERNET_FQDN_PORT"}`)

	must(t, ts, http.MethodPost, "/global/backendServices",
		`{"name":"bs","backends":[{"group":"projects/`+testProject+`/regions/`+testRegion+`/networkEndpointGroups/run"}]}`)
	wantStatus(t, ts, http.MethodDelete, regional+"/run", "", http.StatusBadRequest)

	agg := must(t, ts, http.MethodGet, "/aggregated/networkEndpointGroups", "")
	items, _ := agg["items"].(map[string]any)

	for _, scope := range []string{"global", "regions/" + testRegion, "zones/" + testZone} {
		if items[scope] == nil {
			t.Errorf("aggregated list lacks %s: %v", scope, agg)
		}
	}
}

func TestSDKGCPProxiesPoliciesAndForwardingTargets(t *testing.T) {
	ts := newGCPLBServer(t)
	link := func(path string) string { return "projects/" + testProject + "/global/" + path }

	must(t, ts, http.MethodPost, "/global/backendServices", `{"name":"bs","protocol":"TCP"}`)
	wantStatus(t, ts, http.MethodPost, "/global/targetTcpProxies",
		`{"name":"tcp","service":"`+link("backendServices/nope")+`"}`, http.StatusBadRequest)
	must(t, ts, http.MethodPost, "/global/targetTcpProxies", `{"name":"tcp","service":"`+link("backendServices/bs")+`"}`)
	must(t, ts, http.MethodPost, "/global/targetTcpProxies", `{"name":"tcp2","service":"`+link("backendServices/bs")+`"}`)
	must(t, ts, http.MethodPost, "/global/targetTcpProxies/tcp/setProxyHeader", `{"proxyHeader":"PROXY_V1"}`)
	wantStatus(t, ts, http.MethodDelete, "/global/backendServices/bs", "", http.StatusBadRequest)

	must(t, ts, http.MethodPost, "/global/forwardingRules",
		`{"name":"fr","target":"`+link("targetTcpProxies/tcp")+`","portRange":"443"}`)
	wantStatus(t, ts, http.MethodDelete, "/global/targetTcpProxies/tcp", "", http.StatusBadRequest)
	must(t, ts, http.MethodPost, "/global/forwardingRules/fr/setTarget", `{"target":"`+link("targetTcpProxies/tcp2")+`"}`)
	must(t, ts, http.MethodDelete, "/global/targetTcpProxies/tcp", "")

	must(t, ts, http.MethodPost, "/global/sslPolicies", `{"name":"tls","profile":"MODERN","minTlsVersion":"TLS_1_2"}`)
	wantStatus(t, ts, http.MethodPost, "/global/sslPolicies", `{"name":"c","profile":"CUSTOM"}`, http.StatusBadRequest)

	if p := must(t, ts, http.MethodGet, "/global/sslPolicies/tls", ""); p["enabledFeatures"] == nil || p["fingerprint"] == nil {
		t.Errorf("sslPolicy = %v", p)
	}

	if f := must(t, ts, http.MethodGet, "/global/sslPolicies/listAvailableFeatures", ""); f["features"] == nil {
		t.Errorf("features = %v", f)
	}

	must(t, ts, http.MethodPost, "/global/httpHealthChecks", `{"name":"legacy"}`)

	pools := "/regions/" + testRegion + "/targetPools"
	must(t, ts, http.MethodPost, pools, `{"name":"pool"}`)
	must(t, ts, http.MethodPost, pools+"/pool/addInstance", `{"instances":[{"instance":"zones/z-a/instances/i1"}]}`)
	must(t, ts, http.MethodPost, pools+"/pool/addHealthCheck",
		`{"healthChecks":[{"healthCheck":"`+link("httpHealthChecks/legacy")+`"}]}`)

	health := must(t, ts, http.MethodPost, pools+"/pool/getHealth", `{"instance":"zones/z-a/instances/i1"}`)
	if h, _ := health["healthStatus"].([]any); len(h) != 1 {
		t.Errorf("getHealth = %v", health)
	}

	wantStatus(t, ts, http.MethodDelete, "/global/httpHealthChecks/legacy", "", http.StatusBadRequest)
	wantStatus(t, ts, http.MethodGet, pools+"/pool/getHealth", "", http.StatusNotFound)
}

func TestSDKGCPValidationAndSSLCertificates(t *testing.T) {
	ts := newGCPLBServer(t)

	for _, tc := range []struct{ path, body string }{
		{"/global/backendServices", `{"name":"a","protocol":"BOGUS"}`},
		{"/global/backendServices", `{"name":"a","loadBalancingScheme":"BOGUS"}`},
		{"/global/backendServices", `{"name":"Bad_Name"}`},
		{"/global/forwardingRules", `{"name":"a","IPProtocol":"BOGUS"}`},
		{"/global/forwardingRules", `{"name":"a","loadBalancingScheme":"BOGUS"}`},
		{"/global/healthChecks", `{"name":"a","type":"BOGUS"}`},
		{"/global/healthChecks", `{"name":"a"}`},
		{"/global/urlMaps", `{"name":"1abc"}`},
	} {
		wantStatus(t, ts, http.MethodPost, tc.path, tc.body, http.StatusBadRequest)
	}

	must(t, ts, http.MethodPost, "/global/healthChecks", `{"name":"hc","type":"HTTP"}`)

	hc := must(t, ts, http.MethodGet, "/global/healthChecks/hc", "")
	if hc["checkIntervalSec"] != float64(5) || hc["httpHealthCheck"].(map[string]any)["port"] != float64(80) {
		t.Errorf("defaults not filled: %v", hc)
	}

	must(t, ts, http.MethodPost, "/global/sslCertificates", `{"name":"self","certificate":"x","privateKey":"secret"}`)
	must(t, ts, http.MethodPost, "/global/sslCertificates",
		`{"name":"managed","type":"MANAGED","managed":{"domains":["a.example.com"]}}`)

	if c := must(t, ts, http.MethodGet, "/global/sslCertificates/self", ""); c["privateKey"] != nil {
		t.Errorf("privateKey returned: %v", c)
	}

	c := must(t, ts, http.MethodGet, "/global/sslCertificates/managed", "")
	if c["managed"].(map[string]any)["status"] != "ACTIVE" || c["expireTime"] == nil {
		t.Errorf("managed cert = %v", c)
	}

	v := must(t, ts, http.MethodPost, "/global/urlMaps/x/validate",
		`{"resource":{"name":"x","defaultService":"global/backendServices/nope"}}`)
	if v["result"].(map[string]any)["loadSucceeded"] != false {
		t.Errorf("validate = %v", v)
	}

	for _, coll := range []string{"forwardingRules", "backendServices", "healthChecks", "urlMaps", "targetHttpProxies"} {
		must(t, ts, http.MethodGet, "/aggregated/"+coll, "")
	}
}

// gcloud decodes a fingerprint and sends it back URL-safe.
func TestSDKGCPURLSafeFingerprintAccepted(t *testing.T) {
	ts := newGCPLBServer(t)
	must(t, ts, http.MethodPost, "/global/backendServices", `{"name":"bs"}`)

	urlSafe := strings.NewReplacer("+", "-", "/", "_")

	for i := range 12 {
		name := "um" + strconv.Itoa(i)
		must(t, ts, http.MethodPost, "/global/urlMaps", `{"name":"`+name+`","defaultService":"global/backendServices/bs"}`)

		fp, _ := must(t, ts, http.MethodGet, "/global/urlMaps/"+name, "")["fingerprint"].(string)
		must(t, ts, http.MethodPut, "/global/urlMaps/"+name,
			`{"name":"`+name+`","defaultService":"global/backendServices/bs","fingerprint":"`+urlSafe.Replace(fp)+`"}`)
	}
}
