package loadbalancer_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestSDKGCPBackendServiceSecretsAreWriteOnly(t *testing.T) {
	ts := newGCPLBServer(t)
	sum := sha256.Sum256([]byte("iap-secret"))
	hash := hex.EncodeToString(sum[:])

	must(t, ts, http.MethodPost, "/global/backendServices", `{"name":"bs",
		"iap":{"enabled":true,"oauth2ClientId":"id","oauth2ClientSecret":"iap-secret"},
		"securitySettings":{"awsV4Authentication":{"accessKeyId":"AKID","accessKey":"aws-secret","originRegion":"r"}}}`)

	check := func(step string) string {
		t.Helper()

		got := must(t, ts, http.MethodGet, "/global/backendServices/bs", "")

		for _, path := range []string{"/global/backendServices", "/aggregated/backendServices"} {
			raw, err := json.Marshal([]any{got, must(t, ts, http.MethodGet, path, "")})
			if err != nil {
				t.Fatal(err)
			}

			if strings.Contains(string(raw), "iap-secret") || strings.Contains(string(raw), "aws-secret") {
				t.Fatalf("%s: secret returned by %s: %s", step, path, raw)
			}
		}

		if iap, _ := got["iap"].(map[string]any); iap["oauth2ClientSecretSha256"] != hash {
			t.Fatalf("%s: iap = %v, want the stored secret's hash", step, iap)
		}

		fp, _ := got["fingerprint"].(string)

		return fp
	}

	check("insert")
	must(t, ts, http.MethodPatch, "/global/backendServices/bs", `{"iap":{"enabled":false,"oauth2ClientSecret":""}}`)

	fp := check("patch")
	must(t, ts, http.MethodPut, "/global/backendServices/bs", `{"name":"bs","fingerprint":"`+fp+`",
		"iap":{"enabled":true,"oauth2ClientId":"id"},"securitySettings":{"awsV4Authentication":{"accessKeyId":"AKID"}}}`)
	check("update")
}

func TestSDKGCPNetworkSecurityPolicy(t *testing.T) {
	ts := newGCPLBServer(t)
	policies := "/regions/" + testRegion + "/securityPolicies"

	must(t, ts, http.MethodPost, policies, `{"name":"netpol","type":"CLOUD_ARMOR_NETWORK"}`)
	must(t, ts, http.MethodPost, policies+"/netpol/addRule",
		`{"priority":100,"action":"allow","networkMatch":{"srcIpRanges":["1.2.3.4/32"]}}`)
	must(t, ts, http.MethodPost, policies+"/netpol/addRule",
		`{"priority":200,"action":"deny","networkMatch":{"ipProtocols":["tcp"]}}`)
	wantStatus(t, ts, http.MethodPost, policies+"/netpol/addRule",
		`{"priority":300,"action":"allow","match":{"versionedExpr":"SRC_IPS_V1"}}`, http.StatusBadRequest)

	def := must(t, ts, http.MethodGet, policies+"/netpol/getRule?priority=2147483647", "")
	if def["networkMatch"] == nil || def["match"] != nil {
		t.Errorf("default rule = %v", def)
	}

	wantStatus(t, ts, http.MethodPatch, policies+"/netpol", `{"type":"CLOUD_ARMOR"}`, http.StatusBadRequest)
	must(t, ts, http.MethodPatch, policies+"/netpol", `{"type":"CLOUD_ARMOR_NETWORK","description":"d"}`)

	must(t, ts, http.MethodPost, "/global/securityPolicies", `{"name":"web"}`)
	wantStatus(t, ts, http.MethodPost, "/global/securityPolicies/web/addRule",
		`{"priority":1,"action":"deny","match":{"versionedExpr":"SRC_IPS_V1"}}`, http.StatusBadRequest)
	wantStatus(t, ts, http.MethodPost, "/global/securityPolicies/web/addRule",
		`{"priority":1,"action":"throttle","match":{"versionedExpr":"SRC_IPS_V1"}}`, http.StatusBadRequest)
}

func TestSDKGCPDocumentedFieldRules(t *testing.T) {
	ts := newGCPLBServer(t)

	for _, tc := range []struct{ path, body string }{
		{"/global/healthChecks", `{"name":"a","type":"TCP","checkIntervalSec":2,"timeoutSec":3}`},
		{"/global/healthChecks", `{"name":"a","type":"TCP","httpHealthCheck":{"port":80}}`},
		{"/global/httpHealthChecks", `{"name":"a","checkIntervalSec":1,"timeoutSec":2}`},
		{"/global/httpHealthChecks", `{"name":"a","requestPath":"/x?y=1"}`},
		{"/global/sslPolicies", `{"name":"a","profile":"MODERN","minTlsVersion":"TLS_1_3"}`},
		{"/global/sslPolicies", `{"name":"a","profile":"FIPS_202205","minTlsVersion":"TLS_1_0"}`},
		{"/regions/" + testRegion + "/targetPools", `{"name":"a","failoverRatio":0.5}`},
	} {
		wantStatus(t, ts, http.MethodPost, tc.path, tc.body, http.StatusBadRequest)
	}

	must(t, ts, http.MethodPost, "/global/sslPolicies", `{"name":"ok","profile":"RESTRICTED","minTlsVersion":"TLS_1_3"}`)
	wantStatus(t, ts, http.MethodPatch, "/global/sslPolicies/ok", `{"description":"d"}`, http.StatusPreconditionFailed)

	must(t, ts, http.MethodPost, "/global/backendServices", `{"name":"web","protocol":"HTTP"}`)
	must(t, ts, http.MethodPost, "/global/backendServices", `{"name":"rpc","protocol":"GRPC"}`)
	must(t, ts, http.MethodPost, "/global/urlMaps", `{"name":"web","defaultService":"global/backendServices/web"}`)
	must(t, ts, http.MethodPost, "/global/urlMaps", `{"name":"rpc","defaultService":"global/backendServices/rpc"}`)
	wantStatus(t, ts, http.MethodPost, "/global/targetGrpcProxies",
		`{"name":"g","urlMap":"global/urlMaps/web"}`, http.StatusBadRequest)
	must(t, ts, http.MethodPost, "/global/targetGrpcProxies", `{"name":"g","urlMap":"global/urlMaps/rpc"}`)
	wantStatus(t, ts, http.MethodPut, "/global/urlMaps/web",
		`{"name":"web","defaultService":"global/backendServices/web"}`, http.StatusPreconditionFailed)
}

func TestSDKGCPSetTargetAndInUseGuards(t *testing.T) {
	ts := newGCPLBServer(t)
	pools := "/regions/" + testRegion + "/targetPools"
	rules := "/regions/" + testRegion + "/forwardingRules"
	poolRef := "projects/" + testProject + pools

	must(t, ts, http.MethodPost, pools, `{"name":"backup"}`)
	must(t, ts, http.MethodPost, pools,
		`{"name":"main","failoverRatio":0.5,"backupPool":"`+poolRef+`/backup"}`)
	wantStatus(t, ts, http.MethodDelete, pools+"/backup", "", http.StatusBadRequest)

	must(t, ts, http.MethodPost, rules, `{"name":"fr","target":"`+poolRef+`/main"}`)

	for _, target := range []string{"nope", poolRef + "/missing", "projects/" + testProject + "/global/targetHttpProxies/x"} {
		wantStatus(t, ts, http.MethodPost, rules+"/fr/setTarget", `{"target":"`+target+`"}`, http.StatusBadRequest)
	}

	must(t, ts, http.MethodPost, rules+"/fr/setTarget", `{"target":"`+poolRef+`/backup"}`)

	must(t, ts, http.MethodPost, "/global/backendServices", `{"name":"a"}`)
	must(t, ts, http.MethodPost, "/global/backendServices", `{"name":"b"}`)
	must(t, ts, http.MethodPost, "/global/urlMaps", `{"name":"um","defaultService":"global/backendServices/a",
		"pathMatchers":[{"name":"m","defaultRouteAction":{"weightedBackendServices":[
			{"backendService":"global/backendServices/b","weight":100}]}}]}`)
	wantStatus(t, ts, http.MethodDelete, "/global/backendServices/b", "", http.StatusBadRequest)
}
