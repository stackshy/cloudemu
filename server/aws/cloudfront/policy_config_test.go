package cloudfront

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cfprov "github.com/stackshy/cloudemu/v2/providers/aws/cloudfront"
)

// TestPolicyConfigAnswers pins the answer to policy configs, refused and
// accepted: the error, or the config as CloudFront stores it.
func TestPolicyConfigAnswers(t *testing.T) {
	const (
		golden = "testdata/policy_configs.golden"
		ok     = "<MinTTL>1</MinTTL><Name>n</Name>"
		orp    = "<Name>n</Name>"
		none   = "<CookiesConfig><CookieBehavior>none</CookieBehavior></CookiesConfig>" +
			"<HeadersConfig><HeaderBehavior>none</HeaderBehavior></HeadersConfig>"
		query = "<QueryStringsConfig><QueryStringBehavior>all</QueryStringBehavior></QueryStringsConfig>"
	)

	params := func(s string) string {
		return ok + "<ParametersInCacheKeyAndForwardedToOrigin>" + s + "</ParametersInCacheKeyAndForwardedToOrigin>"
	}
	cookies := func(behavior, list string) string {
		return "<CookiesConfig><CookieBehavior>" + behavior + "</CookieBehavior>" + list + "</CookiesConfig>"
	}

	var out strings.Builder

	for _, tc := range []struct{ root, inner string }{
		{"CachePolicyConfig", "<MinTTL>1</MinTTL>"},
		{"CachePolicyConfig", ok + "<Comment>" + strings.Repeat("c", 129) + "</Comment>"},
		{"CachePolicyConfig", "<Name>n</Name>"},
		{"CachePolicyConfig", "<Name>n</Name><MinTTL>x</MinTTL>"},
		{"CachePolicyConfig", "<Name>n</Name><MinTTL>-1</MinTTL>"},
		{"CachePolicyConfig", ok + "<MaxTTL>0</MaxTTL>"},
		{"CachePolicyConfig", params(cookies("some", ""))},
		{"CachePolicyConfig", params(cookies("whitelist", ""))},
		{"CachePolicyConfig", params(cookies("whitelist", "<Cookies><Quantity>2</Quantity><Items><Name>a</Name></Items></Cookies>"))},
		{"CachePolicyConfig", params("<HeadersConfig><HeaderBehavior>all</HeaderBehavior></HeadersConfig>")},
		{"CachePolicyConfig", params("<QueryStringsConfig><QueryStringBehavior>no</QueryStringBehavior></QueryStringsConfig>")},
		{"CachePolicyConfig", params(cookies("whitelist", "<Cookies><Items><Name>a&amp;b</Name></Items></Cookies>"))},
		{"CachePolicyConfig", "<Name>a&lt;b</Name><Comment>&amp;</Comment><MinTTL>99999999</MinTTL>"},
		{"CachePolicyConfig", ok + "<Open>"},
		{"OtherConfig", ok},
		{"OriginRequestPolicyConfig", none + query},
		{"OriginRequestPolicyConfig", orp + query},
		{"OriginRequestPolicyConfig", orp + cookies("none", "") + query},
		{"OriginRequestPolicyConfig", orp + none},
		{"OriginRequestPolicyConfig", orp + "<CookiesConfig></CookiesConfig>" + query},
		{"OriginRequestPolicyConfig", orp + none + query + "<Comment>x</Comment>"},
		{"ResponseHeadersPolicyConfig", "<Comment>x</Comment>"},
		{"ResponseHeadersPolicyConfig", orp + "<RemoveHeadersConfig><Quantity>1</Quantity></RemoveHeadersConfig>"},
		{
			"ResponseHeadersPolicyConfig",
			orp + "<CorsConfig><AccessControlAllowOrigins><Quantity>x</Quantity></AccessControlAllowOrigins></CorsConfig>",
		},
		{"ResponseHeadersPolicyConfig", orp + " <!-- kept --> <Comment>x</Comment>"},
	} {
		h := New(cfprov.New(config.NewOptions()))
		seg := map[string]string{"O": "origin-request-policy", "R": "response-headers-policy"}[tc.root[:1]]

		if seg == "" || tc.root == "OtherConfig" {
			seg = "cache-policy"
		}

		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, apiPrefix+"/"+seg,
			strings.NewReader("<"+tc.root+` xmlns="`+xmlns+`">`+tc.inner+"</"+tc.root+">")))

		body := regexp.MustCompile("<RequestId>[^<]*</RequestId>|(?s)^.*</LastModifiedTime>").ReplaceAllString(w.Body.String(), "")
		fmt.Fprintf(&out, "%s %s\n  %d %s\n", tc.root, tc.inner, w.Code, strings.TrimSpace(body))
	}

	if *updateErrorsGolden {
		if err := os.WriteFile(golden, []byte(out.String()), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}

	if out.String() != string(want) {
		t.Errorf("the answers differ from %s, got:\n%s", golden, out.String())
	}
}
