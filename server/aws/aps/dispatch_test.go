package aps_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/aws/aps"
)

// TestMatches verifies the handler claims exactly the APS path shapes and
// ARN-scoped /tags paths, and never a sibling service's tag ARN.
func TestMatches(t *testing.T) {
	h := aps.New(nil)

	cases := []struct {
		method string
		path   string
		want   bool
	}{
		{http.MethodGet, "/workspaces", true},                                // ListWorkspaces
		{http.MethodPost, "/workspaces", true},                               // CreateWorkspace
		{http.MethodGet, "/workspaces/ws-abc", true},                         // DescribeWorkspace
		{http.MethodDelete, "/workspaces/ws-abc", true},                      // DeleteWorkspace
		{http.MethodPost, "/workspaces/ws-abc/alias", true},                  // UpdateWorkspaceAlias
		{http.MethodPost, "/workspaces/ws-abc/logging", true},                // CreateLoggingConfiguration
		{http.MethodGet, "/workspaces/ws-abc/rulegroupsnamespaces", true},    // ListRuleGroupsNamespaces
		{http.MethodPut, "/workspaces/ws-abc/rulegroupsnamespaces/r1", true}, // PutRuleGroupsNamespace
		{http.MethodGet, "/workspaces/ws-abc/alertmanager/definition", true}, // DescribeAlertManagerDefinition
		{http.MethodGet, "/tags/arn:aws:aps:us-east-1:1:workspace%2Fws-abc", true},
		{http.MethodPost, "/tags/arn:aws:aps:us-east-1:1:workspace%2Fws-abc", true},
		{http.MethodGet, "/tags/arn:aws:airflow:us-east-1:1:environment%2Fe", false}, // sibling MWAA ARN
		{http.MethodGet, "/tags/arn:aws:appflow:us-east-1:1:flow%2Ff", false},        // sibling AppFlow ARN
		{http.MethodPost, "/workspaces/ws-abc/logging/query", true},
		{http.MethodPut, "/workspaces/ws-abc/policy", true},
		{http.MethodPatch, "/workspaces/ws-abc/configuration", true},
		{http.MethodPost, "/workspaces/ws-abc/anomalydetectors", true},
		{http.MethodPut, "/workspaces/ws-abc/anomalydetectors/ad-1", true},
		{http.MethodGet, "/workspaces/ws-abc/logging/other", false},
		{http.MethodGet, "/workspaces/ws-abc/alertmanager", false},                  // incomplete alertmanager shape
		{http.MethodGet, "/workspaces/ws-abc/unknown", false},                       // unknown sub-resource
		{http.MethodGet, "/workspaces/ws-abc/rulegroupsnamespaces/r1/extra", false}, // too deep
		{http.MethodGet, "/some-bucket", false},                                     // arbitrary bucket op
	}

	for _, tc := range cases {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		if got := servetest.Claims(h, r); got != tc.want {
			t.Errorf("claims(%s %s) = %v, want %v", tc.method, tc.path, got, tc.want)
		}
	}
}

// TestMatchesBySignature covers the paths that belong to APS only when the
// request is signed for it, or not signed for another service.
func TestMatchesBySignature(t *testing.T) {
	h := aps.New(nil)

	for _, tc := range []struct {
		path    string
		service string
		want    bool
	}{
		{"/tags/not-an-arn", "aps", true},
		{"/tags/not-an-arn", "eks", false},
		{"/tags/not-an-arn", "", false},
		{"/scrapers", "aps", true},
		{"/scrapers/s-1", "aps", true},
		{"/scrapers/s-1/logging-configuration", "aps", true},
		{"/scrapers/s-1/other", "aps", false},
		{"/scraperconfiguration", "aps", true},
		{"/scraperconfiguration/x", "aps", false},
		{"/scrapers", "", false},
		{"/scrapers/obj.txt", "", false},
		{"/scraperconfiguration", "", false},
		{"/workspaces/ws-1", "", true},
		{"/scrapers", "s3", false},
		{"/scrapers/s-1", "s3", false},
		{"/scraperconfiguration", "s3", false},
		{"/workspaces/ws-1/configuration", "aps", true},
		{"/workspaces/ws-1/configuration", "grafana", false},
	} {
		r := httptest.NewRequest(http.MethodGet, tc.path, nil)
		if tc.service != "" {
			r.Header.Set("X-Amz-Date", "20260101T000000Z")
			r.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=test/20260101/us-east-1/"+tc.service+
				"/aws4_request, SignedHeaders=host, Signature=x")
		}

		if got := servetest.Claims(h, r); got != tc.want {
			t.Errorf("claims(%s signed for %q) = %v, want %v", tc.path, tc.service, got, tc.want)
		}
	}
}
