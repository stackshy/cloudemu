package gcp_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestGuardNoCatchAllGCP asks every handler of the GCP server, built the way
// serve builds it, whether it claims a request for an API or a collection
// that does not exist. No handler may claim one; the listener answers it
// not-implemented. servetest.CatchAllFile lists today's catch-alls.
func TestGuardNoCatchAllGCP(t *testing.T) {
	srv := goldenServer()

	req := func(method, target string) func() *http.Request {
		return func() *http.Request {
			r := httptest.NewRequest(method, target, strings.NewReader("{}"))
			r.Header.Set("Content-Type", "application/json")

			return r
		}
	}

	servetest.CheckNoCatchAll(t, "gcp", srv.Handlers(), map[string]func() *http.Request{
		"location-collection": req(http.MethodGet, goldenLoc+"/cloudemuNoSuchThings/x"),
		"project-collection":  req(http.MethodPost, "/v1/projects/demo/cloudemuNoSuchThings"),
		"global-collection":   req(http.MethodGet, "/v1/cloudemuNoSuchThings"),
		"api-path":            req(http.MethodGet, "/cloudemu-no-such-api/v1/things"),
	})
}
