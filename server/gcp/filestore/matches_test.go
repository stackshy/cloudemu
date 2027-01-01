package filestore

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	fsprov "github.com/stackshy/cloudemu/v2/providers/gcp/filestore"
	"github.com/stackshy/cloudemu/v2/services/filestore/driver"
)

// newHandler returns a handler over a fresh Filestore backend.
func newHandler() *Handler { return New(fsprov.New(config.NewOptions())) }

func req(t *testing.T, method, path, body string) *http.Request {
	t.Helper()

	var r *http.Request
	if body == "" {
		r, _ = http.NewRequest(method, path, http.NoBody)
	} else {
		r, _ = http.NewRequest(method, path, strings.NewReader(body))
	}

	return r
}

// TestMatchesCreateByContent guards the create-body disambiguation: a Filestore
// create body (fileShares/networks) is claimed; a Memorystore Redis create body
// is not, so it falls through.
func TestMatchesCreateByContent(t *testing.T) {
	h := newHandler()

	const path = "/v1/projects/p/locations/us/instances"

	cases := []struct {
		name string
		body string
		want bool
	}{
		{"fileShares", `{"tier":"BASIC_HDD","fileShares":[{"name":"s","capacityGb":"1024"}]}`, true},
		{"networks", `{"tier":"BASIC_HDD","networks":[{"network":"default"}]}`, true},
		{"redis-body", `{"tier":"BASIC","memorySizeGb":1}`, false},
		{"empty-body", `{}`, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := servetest.Claims(h, req(t, http.MethodPost, path, tc.body)); got != tc.want {
				t.Errorf("claims(POST %s) = %v, want %v", tc.body, got, tc.want)
			}
		})
	}
}

// TestMatchesItemByOwnership guards that an item GET/PATCH/DELETE/:restore is claimed
// only when this store owns the instance, so Memorystore's item traffic falls
// through.
func TestMatchesItemByOwnership(t *testing.T) {
	h := newHandler()

	const item = "/v1/projects/p/locations/us/instances/x"

	if servetest.Claims(h, req(t, http.MethodGet, item, "")) {
		t.Fatalf("Matches(GET item) = true before create, want false")
	}

	if !servetest.Claims(h, req(t, http.MethodPost, item+":restore", `{}`)) {
		t.Error("Matches(POST item:restore) = false before create, want true: only Filestore has the verb")
	}

	if _, err := h.fs.CreateInstance(t.Context(), &driver.InstanceConfig{
		Name: "projects/p/locations/us/instances/x", Tier: driver.TierBasicHDD,
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}

	for _, m := range []string{http.MethodGet, http.MethodPatch, http.MethodDelete} {
		if !servetest.Claims(h, req(t, m, item, "")) {
			t.Errorf("claims(%s item) = false after create, want true", m)
		}
	}

	if !servetest.Claims(h, req(t, http.MethodPost, item+":restore", `{}`)) {
		t.Error("Matches(POST item:restore) = false after create, want true")
	}
}

// TestMatchesListByOwnership guards that the bare LIST is claimed only when this
// store owns an instance in the addressed location.
func TestMatchesListByOwnership(t *testing.T) {
	h := newHandler()

	const list = "/v1/projects/p/locations/us/instances"

	if servetest.Claims(h, req(t, http.MethodGet, list, "")) {
		t.Fatalf("Matches(LIST) = true with empty store, want false (falls through to Memorystore)")
	}

	if _, err := h.fs.CreateInstance(t.Context(), &driver.InstanceConfig{
		Name: "projects/p/locations/us/instances/x", Tier: driver.TierBasicHDD,
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}

	if !servetest.Claims(h, req(t, http.MethodGet, list, "")) {
		t.Errorf("claims(LIST) = false after create, want true")
	}

	// A different location this store does not populate falls through.
	if servetest.Claims(h, req(t, http.MethodGet, "/v1/projects/p/locations/eu/instances", "")) {
		t.Errorf("claims(LIST other-location) = true, want false")
	}
}

// TestMatchesDefersOperations guards that operation polls are left to the
// shared lro.Handler, which reads the provider's records.
func TestMatchesDefersOperations(t *testing.T) {
	if servetest.Claims(newHandler(), req(t, http.MethodGet, "/v1/projects/p/locations/us/operations/op-1", "")) {
		t.Error("Matches(operations) = true, want false")
	}
}
