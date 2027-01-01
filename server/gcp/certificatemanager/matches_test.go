package certificatemanager

import (
	"net/http"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	certmanagerprovider "github.com/stackshy/cloudemu/v2/providers/gcp/certificatemanager"
	"github.com/stackshy/cloudemu/v2/providers/operations"
)

func newHandler() *Handler {
	mock := certmanagerprovider.New(config.NewOptions(config.WithProjectID("p")), operations.New(config.RealClock{}, operations.Limits{}))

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
		{"certificates collection", "/v1/projects/p/locations/global/certificates", true},
		{"certificate item", "/v1/projects/p/locations/global/certificates/c", true},
		{"certificateMaps collection", "/v1/projects/p/locations/global/certificateMaps", true},
		{"certificateMap item", "/v1/projects/p/locations/global/certificateMaps/m", true},
		{"dnsAuthorizations collection", "/v1/projects/p/locations/global/dnsAuthorizations", true},
		{"dnsAuthorization item", "/v1/projects/p/locations/global/dnsAuthorizations/a", true},
		{"environments space (composer)", "/v1/projects/p/locations/us-central1/environments/e", false},
		{"streams space (datastream)", "/v1/projects/p/locations/us-central1/streams/s", false},
		{"deliveryPipelines space (clouddeploy)", "/v1/projects/p/locations/us-central1/deliveryPipelines/d", false},
		{"instances space (memorystore/filestore)", "/v1/projects/p/locations/us-central1/instances/i", false},
		{"clusters space (gke)", "/v1/projects/p/locations/us-central1/clusters/c", false},
		{"regions space (dataproc)", "/v1/projects/p/regions/us-central1/certificates", false},
		{"bare location", "/v1/projects/p/locations/global", false},
		{"non-v1 path", "/dns/v1/projects/p/locations/global/certificates", false},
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
