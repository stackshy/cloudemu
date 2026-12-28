// Matches-scoping guard for the operations claim: a named operation poll or
// :cancel is claimed only when the GKE mock recorded that op, so foreign-service
// operations fall through to the shared LRO handler instead of being shadowed.

package gke_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	providergke "github.com/stackshy/cloudemu/v2/providers/gcp/gke"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	gke "github.com/stackshy/cloudemu/v2/server/gcp/gke"
	gkedriver "github.com/stackshy/cloudemu/v2/services/gke/driver"
)

func TestHandlerMatchesScopesOperationClaims(t *testing.T) {
	opts := config.NewOptions(
		config.WithClock(config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))),
		config.WithRegion("us-central1"),
		config.WithProjectID("demo"),
	)
	m := providergke.New(opts, operations.New(opts.Clock, operations.Limits{}))
	h := gke.New(m)

	_, op, err := m.CreateCluster(context.Background(), &gkedriver.CreateClusterInput{
		Name:     "k1",
		Location: "us-central1",
	})
	if err != nil {
		t.Fatalf("create cluster: %v", err)
	}

	base := "/v1/projects/demo/locations/us-central1/operations/"

	cases := []struct {
		name   string
		method string
		path   string
		want   bool
	}{
		{"own op GET", http.MethodGet, base + op.Name, true},
		{"own op cancel", http.MethodPost, base + op.Name + ":cancel", true},
		{"foreign op GET", http.MethodGet, base + "op-foreign", false},
		{"foreign op cancel", http.MethodPost, base + "op-foreign:cancel", false},
		{"operations list", http.MethodGet, "/v1/projects/demo/locations/us-central1/operations", true},
	}

	for _, tc := range cases {
		req, _ := http.NewRequest(tc.method, tc.path, http.NoBody)
		if got := servetest.Claims(h, req); got != tc.want {
			t.Errorf("%s: claims(%s) = %v, want %v", tc.name, tc.path, got, tc.want)
		}
	}
}
