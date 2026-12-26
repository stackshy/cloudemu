package artifactregistry_test

import (
	"net/http"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/gcp/artifactregistry"
)

// TestHandlerStopsClaimingOperationsWhenRegistryWired: server/gcp/lro answers every verb on an
// operation name, also with 404 for one nobody made, so this handler claims
// none of them.
func TestHandlerStopsClaimingOperationsWhenRegistryWired(t *testing.T) {
	h := artifactregistry.New(nil)

	const base = "/v1/projects/demo/locations/us-central1/"

	for _, tc := range []struct {
		method, path string
		want         bool
	}{
		{http.MethodGet, "operations/op-1", false},
		{http.MethodPost, "operations/op-1:cancel", false},
		{http.MethodDelete, "operations/op-1", false},
		{http.MethodGet, "operations", false},
		{http.MethodGet, "repositories", true},
	} {
		req, err := http.NewRequestWithContext(t.Context(), tc.method, base+tc.path, http.NoBody)
		if err != nil {
			t.Fatal(err)
		}

		if got := servetest.Claims(h, req); got != tc.want {
			t.Errorf("claims(%s %s) = %v, want %v", tc.method, tc.path, got, tc.want)
		}
	}
}
