package workflows

import (
	"net/http"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	workflowsprovider "github.com/stackshy/cloudemu/v2/providers/gcp/workflows"
	"github.com/stackshy/cloudemu/v2/providers/operations"
)

func newHandler() *Handler {
	mock := workflowsprovider.New(config.NewOptions(config.WithProjectID("p")), operations.New(config.RealClock{}, operations.Limits{}))

	return New(mock)
}

func request(method, path string) *http.Request {
	r, _ := http.NewRequest(method, "http://x"+path, nil)

	return r
}

func TestMatchesNarrowing(t *testing.T) {
	h := newHandler()

	cases := []struct {
		name string
		path string
		want bool
	}{
		{"workflows collection", "/v1/projects/p/locations/us-central1/workflows", true},
		{"workflow item", "/v1/projects/p/locations/us-central1/workflows/wf", true},
		{"workflow revisions verb", "/v1/projects/p/locations/us-central1/workflows/wf:listRevisions", true},
		{"unknown workflow verb", "/v1/projects/p/locations/us-central1/workflows/wf:run", false},
		{"empty workflow id before verb", "/v1/projects/p/locations/us-central1/workflows/:listRevisions", false},
		{"environments space (composer)", "/v1/projects/p/locations/us-central1/environments/e", false},
		{"deliveryPipelines space (clouddeploy)", "/v1/projects/p/locations/us-central1/deliveryPipelines/dp", false},
		{"instances space (memorystore/filestore)", "/v1/projects/p/locations/us-central1/instances/i", false},
		{"jobs space (scheduler)", "/v1/projects/p/locations/us-central1/jobs/j", false},
		{"regions space (dataproc)", "/v1/projects/p/regions/us-central1/workflows", false},
		{"bare location", "/v1/projects/p/locations/us-central1", false},
		{"non-v1 path", "/dns/v1/projects/p/locations/us-central1/workflows", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := servetest.Claims(h, request(http.MethodGet, tc.path)); got != tc.want {
				t.Fatalf("claims(%s) = %v, want %v", tc.path, got, tc.want)
			}
		})
	}
}

// TestMatchesYieldsOperationsToSharedPoller: server/gcp/lro answers every operation
// poll, also with 404 for a name nobody made, so this handler claims none.
func TestMatchesYieldsOperationsToSharedPoller(t *testing.T) {
	if servetest.Claims(newHandler(), request(http.MethodGet, "/v1/projects/p/locations/us-central1/operations/op-1")) {
		t.Fatal("handler claims an operation poll")
	}
}

// TestParseRouteVerb locks the colon custom-method parsing: the verb is split
// off the workflow id, unknown verbs are not claimed, and plain items keep an
// empty verb.
func TestParseRouteVerb(t *testing.T) {
	cases := []struct {
		name     string
		path     string
		wantOK   bool
		wantName string
		wantVerb string
	}{
		{
			name:     "plain workflow item",
			path:     "/v1/projects/p/locations/us-central1/workflows/wf",
			wantOK:   true,
			wantName: "wf",
		},
		{
			name:     "listRevisions verb",
			path:     "/v1/projects/p/locations/us-central1/workflows/wf:listRevisions",
			wantOK:   true,
			wantName: "wf",
			wantVerb: "listRevisions",
		},
		{
			name:   "unknown verb",
			path:   "/v1/projects/p/locations/us-central1/workflows/wf:run",
			wantOK: false,
		},
		{
			name:   "empty id before verb",
			path:   "/v1/projects/p/locations/us-central1/workflows/:listRevisions",
			wantOK: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rt, ok := parseRoute(tc.path)
			if ok != tc.wantOK {
				t.Fatalf("parseRoute(%s) ok = %v, want %v", tc.path, ok, tc.wantOK)
			}

			if !ok {
				return
			}

			if rt.name != tc.wantName || rt.verb != tc.wantVerb {
				t.Fatalf("parseRoute(%s) = name %q, verb %q; want name %q, verb %q",
					tc.path, rt.name, rt.verb, tc.wantName, tc.wantVerb)
			}
		})
	}
}
