package cloudids

import (
	"net/http"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	cloudidsprovider "github.com/stackshy/cloudemu/v2/providers/gcp/cloudids"
	"github.com/stackshy/cloudemu/v2/providers/operations"
)

func newHandler() *Handler {
	mock := cloudidsprovider.New(config.NewOptions(config.WithProjectID("p")), operations.New(config.RealClock{}, operations.Limits{}))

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
		{"endpoints collection", "/v1/projects/p/locations/us-central1/endpoints", true},
		{"endpoint item", "/v1/projects/p/locations/us-central1/endpoints/e", true},
		{"connectors space (vpcaccess)", "/v1/projects/p/locations/us-central1/connectors/c", false},
		{"environments space (composer)", "/v1/projects/p/locations/us-central1/environments/e", false},
		{"streams space (datastream)", "/v1/projects/p/locations/us-central1/streams/s", false},
		{"certificates space (certmanager)", "/v1/projects/p/locations/us-central1/certificates/c", false},
		{"instances space (memorystore/filestore)", "/v1/projects/p/locations/us-central1/instances/i", false},
		{"regions space (dataproc)", "/v1/projects/p/regions/us-central1/endpoints", false},
		{"bare location", "/v1/projects/p/locations/us-central1", false},
		{"non-v1 path", "/compute/v1/projects/p/locations/us-central1/endpoints", false},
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
