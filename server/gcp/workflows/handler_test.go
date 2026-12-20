package workflows

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestPageSize locks the two page-size profiles: workflow lists use 500/500,
// while :listRevisions uses the real 20 default and 100 ceiling. Invalid or
// non-positive values fall back to the default.
func TestPageSize(t *testing.T) {
	cases := []struct {
		name  string
		query string
		fn    func(*http.Request) int
		want  int
	}{
		{"workflows default", "", pageSize, defaultPageSize},
		{"workflows cap", "?pageSize=5000", pageSize, maxPageSize},
		{"workflows explicit", "?pageSize=25", pageSize, 25},
		{"revisions default", "", revisionPageSize, revisionDefaultPageSize},
		{"revisions cap", "?pageSize=500", revisionPageSize, revisionMaxPageSize},
		{"revisions explicit", "?pageSize=25", revisionPageSize, 25},
		{"revisions invalid", "?pageSize=nope", revisionPageSize, revisionDefaultPageSize},
		{"revisions zero", "?pageSize=0", revisionPageSize, revisionDefaultPageSize},
		{"revisions negative", "?pageSize=-3", revisionPageSize, revisionDefaultPageSize},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := request(http.MethodGet,
				"/v1/projects/p/locations/us-central1/workflows/wf"+tc.query)

			if got := tc.fn(r); got != tc.want {
				t.Fatalf("pageSize(%q) = %d, want %d", tc.query, got, tc.want)
			}
		})
	}
}

// TestListRevisionsMethodNotAllowed proves the custom method is GET-only.
func TestListRevisionsMethodNotAllowed(t *testing.T) {
	h := newHandler()
	rr := httptest.NewRecorder()

	h.ServeHTTP(rr, request(http.MethodPost,
		"/v1/projects/p/locations/us-central1/workflows/wf:listRevisions"))

	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST :listRevisions status = %d, want %d", rr.Code, http.StatusMethodNotAllowed)
	}
}

// TestUnknownWorkflowVerbNotServed proves this handler does not claim arbitrary
// colon custom methods on a workflow.
func TestUnknownWorkflowVerbNotServed(t *testing.T) {
	h := newHandler()
	rr := httptest.NewRecorder()

	h.ServeHTTP(rr, request(http.MethodGet,
		"/v1/projects/p/locations/us-central1/workflows/wf:run"))

	if rr.Code != http.StatusNotFound {
		t.Fatalf("unknown verb status = %d, want %d", rr.Code, http.StatusNotFound)
	}
}
