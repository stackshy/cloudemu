package grafana_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/aws/grafana"
)

// TestMatches verifies the handler claims exactly the Grafana path shapes and
// ARN-scoped /tags paths, and never a sibling service's tag ARN.
func TestMatches(t *testing.T) {
	h := grafana.New(nil)

	const gArn = "/tags/arn:aws:grafana:us-east-1:1:%2Fworkspaces%2Fg-0123456789"

	cases := []struct {
		method string
		path   string
		want   bool
	}{
		{http.MethodGet, "/workspaces", true},                                        // ListWorkspaces
		{http.MethodPost, "/workspaces", true},                                       // CreateWorkspace
		{http.MethodGet, "/workspaces/g-0123456789", true},                           // DescribeWorkspace
		{http.MethodPut, "/workspaces/g-0123456789", true},                           // UpdateWorkspace
		{http.MethodDelete, "/workspaces/g-0123456789", true},                        // DeleteWorkspace
		{http.MethodGet, "/workspaces/g-0123456789/configuration", true},             // DescribeWorkspaceConfiguration
		{http.MethodPut, "/workspaces/g-0123456789/configuration", true},             // UpdateWorkspaceConfiguration
		{http.MethodGet, "/workspaces/g-0123456789/authentication", true},            // DescribeWorkspaceAuthentication
		{http.MethodPost, "/workspaces/g-0123456789/authentication", true},           // UpdateWorkspaceAuthentication
		{http.MethodPost, "/workspaces/g-0123456789/apikeys", true},                  // CreateWorkspaceApiKey
		{http.MethodDelete, "/workspaces/g-0123456789/apikeys/a%2Fb", true},          // DeleteWorkspaceApiKey
		{http.MethodGet, "/workspaces/g-0123456789/serviceaccounts/1/tokens", true},  // ListWorkspaceServiceAccountTokens
		{http.MethodPost, "/workspaces/g-0123456789/licenses/ENTERPRISE", true},      // AssociateLicense
		{http.MethodPatch, "/workspaces/g-0123456789/permissions", true},             // UpdatePermissions
		{http.MethodGet, "/versions", false},                                         // unsigned: an S3 bucket named versions
		{http.MethodGet, gArn, true},                                                 // ListTagsForResource
		{http.MethodPost, gArn, true},                                                // TagResource
		{http.MethodGet, "/tags/arn:aws:airflow:us-east-1:1:environment%2Fx", false}, // sibling MWAA ARN
		{http.MethodGet, "/tags/arn:aws:appflow:us-east-1:1:flow%2Fmy-flow", false},  // sibling AppFlow ARN
		{http.MethodPut, "/workspaces", false},                                       // create is POST, not PUT
		{http.MethodGet, "/workspaces/g-0123456789/unknown", false},                  // unknown sub-resource
		{http.MethodGet, "/workspaces/g-0123456789/configuration/extra", false},      // deeper path is not an op
		{http.MethodGet, "/some-bucket", false},                                      // arbitrary bucket op
	}

	for _, tc := range cases {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		if got := servetest.Claims(h, r); got != tc.want {
			t.Errorf("claims(%s %s) = %v, want %v", tc.method, tc.path, got, tc.want)
		}
	}
}

// TestVersionsPathIsScopedBySignature checks that GET /versions reaches Grafana
// only when signed for it: the same path lists an S3 bucket named "versions".
func TestVersionsPathIsScopedBySignature(t *testing.T) {
	h := grafana.New(nil)

	for service, want := range map[string]bool{"grafana": true, "s3": false} {
		r := httptest.NewRequest(http.MethodGet, "/versions", nil)
		r.Header.Set("X-Amz-Date", "20260101T000000Z")
		r.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=AKID/20260101/us-east-1/"+service+
			"/aws4_request, SignedHeaders=host;x-amz-date, Signature=00")

		if got := servetest.Claims(h, r); got != want {
			t.Errorf("Matches(GET /versions signed for %s) = %v, want %v", service, got, want)
		}
	}
}
