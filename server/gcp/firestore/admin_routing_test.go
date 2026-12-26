package firestore

import (
	"net/http"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestAdminMatchesDisambiguation locks the routing contract between the admin
// handler and the greedy data-plane handler: the admin handler claims the
// databases / indexes / fields shapes and defers every .../documents path
// (and colon custom-methods) to the data plane.
func TestAdminMatchesDisambiguation(t *testing.T) {
	admin := NewAdmin()
	data := New(nil)

	cases := []struct {
		method    string
		path      string
		wantAdmin bool
	}{
		// Admin-owned.
		{http.MethodPost, "/v1/projects/p/databases", true},
		{http.MethodGet, "/v1/projects/p/databases", true},
		{http.MethodGet, "/v1/projects/p/databases/db1", true},
		{http.MethodPatch, "/v1/projects/p/databases/db1", true},
		{http.MethodDelete, "/v1/projects/p/databases/db1", true},
		{http.MethodPost, "/v1/projects/p/databases/db1/collectionGroups/cities/indexes", true},
		{http.MethodGet, "/v1/projects/p/databases/db1/collectionGroups/cities/indexes/idx-1", true},
		// collectionGroups/.../fields is admin-owned (single-field index/TTL config).
		{http.MethodGet, "/v1/projects/p/databases/db1/collectionGroups/cities/fields", true},
		{http.MethodGet, "/v1/projects/p/databases/db1/collectionGroups/cities/fields/basic", true},
		{http.MethodPatch, "/v1/projects/p/databases/db1/collectionGroups/cities/fields/basic", true},
		{http.MethodGet, "/v1/projects/p/databases/db1/collectionGroups/__default__/fields/*", true},

		// Data-plane-owned: admin must defer. The operations handler, registered
		// before both, takes the operation paths.
		{http.MethodGet, "/v1/projects/p/databases/db1/operations/op-1", false},
		{http.MethodPost, "/v1/projects/p/databases/db1/documents/cities", false},
		{http.MethodGet, "/v1/projects/p/databases/db1/documents/cities/SF", false},
		{http.MethodPost, "/v1/projects/p/databases/db1/documents:commit", false},
		{http.MethodPost, "/v1/projects/p/databases/db1/documents:runQuery", false},
		{http.MethodPost, "/v1/projects/p/databases/db1:exportDocuments", true},
	}

	for _, c := range cases {
		r, _ := http.NewRequest(c.method, c.path, nil)

		if got := servetest.Claims(admin, r); got != c.wantAdmin {
			t.Errorf("servetest.Claims(admin, %s %s)=%v want %v", c.method, c.path, got, c.wantAdmin)
		}

		// The data-plane handler greedily matches every /v1/projects/ path, so
		// registration order (admin first) is what actually separates them.
		if !servetest.Claims(data, r) {
			t.Errorf("data-servetest.Claims(plane, %s %s)=false; expected greedy match", c.method, c.path)
		}
	}
}

func TestOperationsMatches(t *testing.T) {
	ops := NewOperations(nil)

	for path, want := range map[string]bool{
		"/v1/projects/p/databases/db1/operations/op-1":        true,
		"/v1/projects/p/databases/(default)/operations/op-1":  true,
		"/v1/projects/p/databases/db1/operations":             false,
		"/v1/projects/p/databases/db1/operations/op-1:cancel": false,
		"/v1/projects/p/databases/db1/documents/operations":   false,
		"/v1/projects/p/locations/l/operations/op-1":          false,
		"/v2/projects/p/databases/db1/operations/op-1":        false,
	} {
		r, _ := http.NewRequest(http.MethodGet, path, nil)

		if got := servetest.Claims(ops, r); got != want {
			t.Errorf("claims(%s) = %v, want %v", path, got, want)
		}
	}
}
