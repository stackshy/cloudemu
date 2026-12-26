package clouddeploy

import (
	"net/http"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	clouddeployprovider "github.com/stackshy/cloudemu/v2/providers/gcp/clouddeploy"
	"github.com/stackshy/cloudemu/v2/providers/operations"
)

func newHandler() *Handler {
	mock := clouddeployprovider.New(config.NewOptions(config.WithProjectID("p")), operations.New(config.RealClock{}, operations.Limits{}))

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
		{"deliveryPipelines collection", "/v1/projects/p/locations/us-central1/deliveryPipelines", true},
		{"deliveryPipeline item", "/v1/projects/p/locations/us-central1/deliveryPipelines/web", true},
		{"targets collection", "/v1/projects/p/locations/us-central1/targets", true},
		{"target item", "/v1/projects/p/locations/us-central1/targets/prod", true},
		{"environments space (composer)", "/v1/projects/p/locations/us-central1/environments/e", false},
		{"instances space (memorystore/filestore)", "/v1/projects/p/locations/us-central1/instances/i", false},
		{"clusters space (gke)", "/v1/projects/p/locations/us-central1/clusters/c", false},
		{"jobs space (scheduler)", "/v1/projects/p/locations/us-central1/jobs/j", false},
		{"regions space (dataproc)", "/v1/projects/p/regions/us-central1/targets", false},
		{"bare location", "/v1/projects/p/locations/us-central1", false},
		{"non-v1 path", "/dns/v1/projects/p/locations/us-central1/targets", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := servetest.Claims(h, request(http.MethodGet, tc.path)); got != tc.want {
				t.Fatalf("claims(%s) = %v, want %v", tc.path, got, tc.want)
			}
		})
	}
}

// TestMatchesOperationsYieldToPoller: server/gcp/lro answers every operation
// poll, also with 404 for a name nobody made, so this handler claims none.
func TestMatchesOperationsYieldToPoller(t *testing.T) {
	if servetest.Claims(newHandler(), request(http.MethodGet, "/v1/projects/p/locations/us-central1/operations/op-1")) {
		t.Fatal("handler claims an operation poll")
	}
}
