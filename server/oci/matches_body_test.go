package oci

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/server/oci/workrequest"
)

// TestMatchesLeaveBodyIntact sends a body larger than any Matches peek limit
// through every handler's Matches and checks the body still reads back whole.
// A gate or a later handler reads the same request, so a Matches that
// truncates the body would let them see a different request.
func TestMatchesLeaveBodyIntact(t *testing.T) {
	d := DriversFrom(cloudemu.NewOCI())
	d.WorkRequests = workrequest.New(config.NewOptions())

	hs := handlers(d)

	// Bigger than every peek limit (the largest is 8 MiB), and valid JSON so a
	// peek that parses it keeps going.
	body := []byte(`{"pad":"` + strings.Repeat("a", 9<<20) + `"}`)

	// Request shapes that reach each body-peeking Matches of every cloud.
	shapes := []struct{ method, path, ctype string }{
		{http.MethodPost, "/TagResource", "application/json"},
		{http.MethodPost, "/UntagResource", "application/json"},
		{http.MethodPost, "/ListTagsForResource", "application/json"},
		{http.MethodPost, "/", "application/x-amz-json-1.1"},
		{http.MethodPost, "/v1/projects/p/locations/l/instances", "application/json"},
		{http.MethodPost, "/v1/projects/p/instances", "application/json"},
		{http.MethodPost, "/v1/projects/p/locations/l/clusters", "application/json"},
		{http.MethodPost, "/v1/projects/p/locations/l/repositories", "application/json"},
		{http.MethodPost, "/v1/projects/p/locations/us-central1-a/instances", "application/json"},
		{http.MethodPost, "/v1/projects/p/locations/l/backupPlans", "application/json"},
		{http.MethodPost, "/v1/projects/p/instances/i/databases", "application/json"},
		{http.MethodPost, "/v1/projects/p/locations/l/endpoints", "application/json"},
		{http.MethodPut, "/bucket/key", "application/octet-stream"},
	}

	for _, h := range hs {
		for _, sh := range shapes {
			req := httptest.NewRequest(sh.method, sh.path, bytes.NewReader(body))
			req.Header.Set("Content-Type", sh.ctype)

			h.Matches(req)

			got, err := io.ReadAll(req.Body)
			if err != nil || !bytes.Equal(got, body) {
				t.Errorf("%s: %s %s left %d of %d body bytes (err %v)",
					fmt.Sprintf("%T", h), sh.method, sh.path, len(got), len(body), err)
			}
		}
	}
}
