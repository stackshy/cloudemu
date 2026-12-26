package gkehub

import (
	"net/http"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	gkehubprovider "github.com/stackshy/cloudemu/v2/providers/gcp/gkehub"
	"github.com/stackshy/cloudemu/v2/providers/operations"
)

func newHandler() *Handler {
	mock := gkehubprovider.New(config.NewOptions(config.WithProjectID("p")), operations.New(config.RealClock{}, operations.Limits{}))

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
		{"memberships collection", "/v1/projects/p/locations/global/memberships", true},
		{"membership item", "/v1/projects/p/locations/global/memberships/m", true},
		{"features collection", "/v1/projects/p/locations/global/features", true},
		{"feature item", "/v1/projects/p/locations/global/features/multiclusteringress", true},
		{"fleets collection", "/v1/projects/p/locations/global/fleets", true},
		{"fleet item", "/v1/projects/p/locations/global/fleets/default", true},
		{"deliveryPipelines space (clouddeploy)", "/v1/projects/p/locations/us-central1/deliveryPipelines/x", false},
		{"backupPlans space (gkebackup)", "/v1/projects/p/locations/us-central1/backupPlans/b", false},
		{"clusters space (gke)", "/v1/projects/p/locations/us-central1/clusters/c", false},
		{"instances space (memorystore)", "/v1/projects/p/locations/us-central1/instances/i", false},
		{"regions space (dataproc)", "/v1/projects/p/regions/us-central1/memberships", false},
		{"bare location", "/v1/projects/p/locations/global", false},
		{"non-v1 path", "/dns/v1/projects/p/locations/global/memberships", false},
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
	if servetest.Claims(newHandler(), request(http.MethodGet, "/v1/projects/p/locations/global/operations/op-1")) {
		t.Fatal("handler claims an operation poll")
	}
}
