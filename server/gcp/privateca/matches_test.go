package privateca

import (
	"net/http"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	privatecaprovider "github.com/stackshy/cloudemu/v2/providers/gcp/privateca"
	"github.com/stackshy/cloudemu/v2/providers/operations"
)

func newHandler() *Handler {
	mock := privatecaprovider.New(config.NewOptions(config.WithProjectID("p")), operations.New(config.RealClock{}, operations.Limits{}))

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
		{"caPools collection", "/v1/projects/p/locations/us-central1/caPools", true},
		{"caPool item", "/v1/projects/p/locations/us-central1/caPools/pool", true},
		{"authorities collection", "/v1/projects/p/locations/us-central1/caPools/pool/certificateAuthorities", true},
		{"authority item", "/v1/projects/p/locations/us-central1/caPools/pool/certificateAuthorities/ca", true},
		{"authority verb", "/v1/projects/p/locations/us-central1/caPools/pool/certificateAuthorities/ca:enable", true},
		{"certificates collection", "/v1/projects/p/locations/us-central1/caPools/pool/certificates", true},
		{"certificate verb", "/v1/projects/p/locations/us-central1/caPools/pool/certificates/c:revoke", true},
		{"templates collection", "/v1/projects/p/locations/us-central1/certificateTemplates", true},
		{"template item", "/v1/projects/p/locations/us-central1/certificateTemplates/t", true},
		{"caPool IAM verb", "/v1/projects/p/locations/us-central1/caPools/pool:getIamPolicy", true},
		{"template IAM verb", "/v1/projects/p/locations/us-central1/certificateTemplates/t:setIamPolicy", true},
		{"caPool unknown verb", "/v1/projects/p/locations/us-central1/caPools/pool:frobnicate", false},
		{"location-level certificates (certificatemanager)", "/v1/projects/p/locations/global/certificates", false},
		{"certificateMaps space (certificatemanager)", "/v1/projects/p/locations/global/certificateMaps", false},
		{"environments space (composer)", "/v1/projects/p/locations/us-central1/environments/e", false},
		{"unknown nested collection", "/v1/projects/p/locations/us-central1/caPools/pool/widgets", false},
		{"bare location", "/v1/projects/p/locations/us-central1", false},
		{"non-v1 path", "/dns/v1/projects/p/locations/us-central1/caPools", false},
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
