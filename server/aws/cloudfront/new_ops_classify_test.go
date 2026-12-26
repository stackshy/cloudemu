package cloudfront

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

func TestClassifyEntityFunctionAndRefListOps(t *testing.T) {
	cases := []struct {
		method, path string
		op           opID
		id           string
	}{
		{http.MethodPost, "/2020-05-31/origin-access-identity/cloudfront", "CreateCloudFrontOriginAccessIdentity", ""},
		{http.MethodGet, "/2020-05-31/origin-access-identity/cloudfront", "ListCloudFrontOriginAccessIdentities", ""},
		{http.MethodGet, "/2020-05-31/origin-access-identity/cloudfront/E1", "GetCloudFrontOriginAccessIdentity", "E1"},
		{http.MethodGet, "/2020-05-31/origin-access-identity/cloudfront/E1/config", "GetCloudFrontOriginAccessIdentityConfig", "E1"},
		{http.MethodPut, "/2020-05-31/origin-access-identity/cloudfront/E1/config", "UpdateCloudFrontOriginAccessIdentity", "E1"},
		{http.MethodDelete, "/2020-05-31/origin-access-identity/cloudfront/E1", "DeleteCloudFrontOriginAccessIdentity", "E1"},
		{http.MethodPut, "/2020-05-31/public-key/K1/config", "UpdatePublicKey", "K1"},
		{http.MethodPut, "/2020-05-31/key-group/G1", "UpdateKeyGroup", "G1"},
		{http.MethodGet, "/2020-05-31/key-group/G1/config", "GetKeyGroupConfig", "G1"},
		{http.MethodPost, "/2020-05-31/function", opCreateFunction, ""},
		{http.MethodGet, "/2020-05-31/function/f", opGetFunction, "f"},
		{http.MethodGet, "/2020-05-31/function/f/describe", opDescribeFunction, "f"},
		{http.MethodPost, "/2020-05-31/function/f/publish", opPublishFunction, "f"},
		{http.MethodPost, "/2020-05-31/function/f/test", opTestFunction, "f"},
		{http.MethodGet, "/2020-05-31/distributionsByKeyGroupId/G1", "ListDistributionsByKeyGroupId", "G1"},
		{http.MethodGet, "/2020-05-31/distributionsByCachePolicyId/P1", "ListDistributionsByCachePolicyId", "P1"},
		{http.MethodDelete, "/2020-05-31/distributionsByCachePolicyId/P1", opUnknown, ""},
		{http.MethodPut, "/2020-05-31/key-group/G1/config", opUnknown, "G1"},
		{http.MethodPut, "/2020-05-31/public-key/K1", opUnknown, "K1"},
		{http.MethodGet, "/2020-05-31/function/f/nope", opUnknown, "f"},
		{http.MethodGet, "/2020-05-31/key-group/G1/config/extra", opUnknown, "G1"},
	}

	for _, tc := range cases {
		op, a := classify(httptest.NewRequest(tc.method, tc.path, http.NoBody))
		if op != tc.op || a.id != tc.id {
			t.Errorf("%s %s = (%q, %q), want (%q, %q)", tc.method, tc.path, op, a.id, tc.op, tc.id)
		}
	}
}

func TestMatchesNewPathSpaces(t *testing.T) {
	h := New(nil)

	for _, p := range []string{
		"/2020-05-31/origin-access-identity/cloudfront", "/2020-05-31/public-key/K1", "/2020-05-31/key-group",
		"/2020-05-31/function/f/publish", "/2020-05-31/distributionsByKeyGroupId/G1",
	} {
		if !servetest.Claims(h, httptest.NewRequest(http.MethodGet, p, http.NoBody)) {
			t.Errorf("claims(%s) = false", p)
		}
	}

	if servetest.Claims(h, httptest.NewRequest(http.MethodGet, "/2020-05-31/functions", http.NoBody)) {
		t.Error("Matches(/functions) = true")
	}
}

func TestParseFunctionARN(t *testing.T) {
	if acct, name := parseFunctionARN("arn:aws:cloudfront::123:function/f1"); acct != "123" || name != "f1" {
		t.Errorf("got (%q, %q)", acct, name)
	}

	if acct, name := parseFunctionARN("arn:aws:cloudfront::123:distribution/E1"); acct != "" || name != "" {
		t.Errorf("distribution ARN parsed as function: (%q, %q)", acct, name)
	}
}
