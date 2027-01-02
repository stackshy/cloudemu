package workflows

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

type errorResponse struct {
	Error struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Status  string `json:"status"`
		Errors  []struct {
			Message string `json:"message"`
			Reason  string `json:"reason"`
		} `json:"errors"`
	} `json:"error"`
}

func assertErrorResponse(t *testing.T, rr *httptest.ResponseRecorder,
	code int, status, reason, message string,
) {
	t.Helper()

	var body errorResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode error body %q: %v", rr.Body.String(), err)
	}

	if body.Error.Code != code || body.Error.Status != status ||
		body.Error.Message != message || len(body.Error.Errors) != 1 ||
		body.Error.Errors[0].Reason != reason || body.Error.Errors[0].Message != message {
		t.Fatalf("error body = %+v, want code %d status %q reason %q message %q",
			body.Error, code, status, reason, message)
	}
}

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

	assertErrorResponse(t, rr, http.StatusMethodNotAllowed, "", "methodNotAllowed", "method not allowed")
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

	assertErrorResponse(t, rr, http.StatusNotFound, "NOT_FOUND", "notFound",
		"unrecognized Cloud Workflows path")
}
