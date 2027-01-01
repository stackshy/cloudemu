package servicenetworking

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	snprov "github.com/stackshy/cloudemu/v2/providers/gcp/servicenetworking"
	"github.com/stackshy/cloudemu/v2/services/servicenetworking/driver"
)

const peeringName = driver.PeeringName

const connPath = "/v1/services/servicenetworking.googleapis.com/connections"

func newTestHandler(t *testing.T) *Handler {
	t.Helper()

	h := New(snprov.New(config.NewOptions()))

	for _, network := range []string{"projects/p/global/networks/a", "projects/p/global/networks/b"} {
		req := httptest.NewRequest(http.MethodPost, connPath,
			strings.NewReader(`{"network":"`+network+`","reservedPeeringRanges":["r1"]}`))
		rec := httptest.NewRecorder()

		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("seed %s: got %d, want 200", network, rec.Code)
		}
	}

	return h
}

func connectionCount(t *testing.T, h *Handler) int {
	t.Helper()

	return len(connections(t, h, driver.AllNetworks))
}

func connections(t *testing.T, h *Handler, network string) []driver.Connection {
	t.Helper()

	conns, err := h.sn.ListConnections(t.Context(), network)
	if err != nil {
		t.Fatal(err)
	}

	return conns
}

// TestRemove_RequiresNetwork pins the data-loss fix: a DELETE with no network
// parameter used to fall through to the "-" catch-all and wipe every stored
// connection, including networks the caller had nothing to do with.
func TestRemove_RequiresNetwork(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		query string
	}{
		{name: "no query string at all", query: ""},
		{name: "empty network parameter", query: "?network="},
		{name: "the wildcard placeholder", query: "?network=-"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			h := newTestHandler(t)

			req := httptest.NewRequest(http.MethodDelete, connPath+"/"+peeringName+tt.query, nil)
			rec := httptest.NewRecorder()

			h.ServeHTTP(rec, req)

			if rec.Code != http.StatusBadRequest {
				t.Errorf("got status %d, want 400", rec.Code)
			}

			if got := connectionCount(t, h); got != 2 {
				t.Errorf("got %d connections left, want 2 — the delete destroyed "+
					"connections it did not name", got)
			}
		})
	}
}

// TestRemove_DeletesOnlyTheNamedNetwork is the other half: a properly targeted
// delete must still work, and must leave its neighbours alone.
func TestRemove_DeletesOnlyTheNamedNetwork(t *testing.T) {
	t.Parallel()

	h := newTestHandler(t)

	req := httptest.NewRequest(http.MethodDelete,
		connPath+"/"+peeringName+"?network=projects/p/global/networks/a", nil)
	rec := httptest.NewRecorder()

	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("got status %d, want 200", rec.Code)
	}

	if got := connectionCount(t, h); got != 1 {
		t.Fatalf("got %d connections left, want 1", got)
	}

	if len(connections(t, h, "projects/p/global/networks/b")) != 1 {
		t.Error("the delete removed the wrong network's connection")
	}
}

// TestUpsert_BodyIsCapped checks the oversized body is rejected rather than
// read into memory unbounded.
func TestUpsert_BodyIsCapped(t *testing.T) {
	t.Parallel()

	h := New(snprov.New(config.NewOptions()))

	huge := `{"reservedPeeringRanges":["` + strings.Repeat("a", 2<<20) + `"]}`
	req := httptest.NewRequest(http.MethodPatch, connPath+"/"+peeringName+"?network=projects/p/global/networks/a",
		strings.NewReader(huge))
	rec := httptest.NewRecorder()

	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest || connectionCount(t, h) != 0 {
		t.Errorf("oversized request = %d, want 400 and no stored connection", rec.Code)
	}
}

// TestCreateListDelete_KeyedByBodyNetwork: a create names its network only in
// the body, the list filters by it, and a DeleteConnectionRequest (with or
// without the :deleteConnection verb in the path) removes it, the sequence
// Terraform's google_service_networking_connection drives.
func TestCreateListDelete_KeyedByBodyNetwork(t *testing.T) {
	t.Parallel()

	const network = "projects/123/global/networks/n1"

	tests := []struct {
		name       string
		deletePath string
	}{
		{name: "deleteConnection verb", deletePath: connPath + "/servicenetworking-googleapis-com:deleteConnection"},
		{name: "verb dropped", deletePath: connPath + "/servicenetworking-googleapis-com"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			h := New(snprov.New(config.NewOptions()))
			serve := func(method, path, body string) string {
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))

				if rec.Code != http.StatusOK {
					t.Fatalf("%s %s: got %d", method, path, rec.Code)
				}

				return rec.Body.String()
			}

			serve(http.MethodPost, connPath, `{"network":"`+network+`","reservedPeeringRanges":["r1"]}`)

			if got := serve(http.MethodGet, connPath+"?network="+network, ""); !strings.Contains(got, `"r1"`) {
				t.Fatalf("list after create = %s, want the connection", got)
			}

			if got := serve(http.MethodPost, tt.deletePath, `{"consumerNetwork":"`+network+`"}`); !strings.Contains(got, "google.protobuf.Empty") {
				t.Fatalf("delete op = %s, want an Empty response", got)
			}

			if got := connectionCount(t, h); got != 0 {
				t.Fatalf("got %d connections after delete, want 0", got)
			}
		})
	}
}

// TestDeleteIsDecidedByMethodAndPath: a DeleteConnectionRequest deletes only on
// POST to a single connection; on a PATCH or a POST to the collection it is not
// a Connection, so it is 400 and keeps the connection.
func TestDeleteIsDecidedByMethodAndPath(t *testing.T) {
	t.Parallel()

	const network = "projects/123/global/networks/n2"

	tests := []struct {
		name      string
		method    string
		path      string
		wantCode  int
		wantCount int
	}{
		{name: "patch keeps it", method: http.MethodPatch, path: connPath + "/-?updateMask=reservedPeeringRanges",
			wantCode: http.StatusBadRequest, wantCount: 1},
		{name: "collection post keeps it", method: http.MethodPost, path: connPath, wantCode: http.StatusBadRequest, wantCount: 1},
		{name: "post to the connection deletes it", method: http.MethodPost, path: connPath + "/" + peeringName,
			wantCode: http.StatusOK, wantCount: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			h := New(snprov.New(config.NewOptions()))

			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, connPath,
				strings.NewReader(`{"network":"`+network+`","reservedPeeringRanges":["r2"]}`)))

			if !strings.Contains(rec.Body.String(), `"peering":"`+peeringName+`"`) ||
				!strings.Contains(rec.Body.String(), `"service":"services/servicenetworking.googleapis.com"`) {
				t.Fatalf("create = %s, want service and peering", rec.Body)
			}

			rec = httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(tt.method, tt.path, strings.NewReader(`{"consumerNetwork":"`+network+`"}`)))

			if rec.Code != tt.wantCode {
				t.Fatalf("%s %s: got %d, want %d", tt.method, tt.path, rec.Code, tt.wantCode)
			}

			if got := connectionCount(t, h); got != tt.wantCount {
				t.Fatalf("got %d connections, want %d", got, tt.wantCount)
			}
		})
	}
}

// TestUnsupportedPathsAreRejected: only the collection and one connection under
// it are served. Any other shape is 501 and changes nothing; without the slash
// a POST used to delete the connection.
func TestUnsupportedPathsAreRejected(t *testing.T) {
	t.Parallel()

	const (
		network = "projects/123/global/networks/n3"
		body    = `{"consumerNetwork":"` + network + `"}`
		created = `{"network":"` + network + `"}`
	)

	tests := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{name: "patch on the collection", method: http.MethodPatch, path: connPath, body: created},
		{name: "put on the collection", method: http.MethodPut, path: connPath, body: created},
		{name: "delete on the collection", method: http.MethodDelete, path: connPath + "?network=" + network},
		{name: "no slash before the peering", method: http.MethodPost, path: connPath + peeringName, body: body},
		{name: "no slash, delete", method: http.MethodDelete, path: connPath + peeringName + "?network=" + network},
		{name: "no slash, patch", method: http.MethodPatch, path: connPath + peeringName, body: created},
		{name: "no slash, list", method: http.MethodGet, path: connPath + peeringName},
		{name: "verb on the collection", method: http.MethodPost, path: connPath + ":deleteConnection", body: created},
		{name: "verb without a peering", method: http.MethodPost, path: connPath + "/:deleteConnection", body: created},
		{name: "trailing slash", method: http.MethodPost, path: connPath + "/", body: created},
		{name: "extra segment", method: http.MethodPost, path: connPath + "/" + peeringName + "/x", body: body},
		{name: "two service segments", method: http.MethodPost, path: "/v1/services/a/b/connections", body: created},
		{name: "get of one connection", method: http.MethodGet, path: connPath + "/" + peeringName},
		{name: "patch with the delete verb", method: http.MethodPatch,
			path: connPath + "/" + peeringName + ":deleteConnection", body: created},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			h := New(snprov.New(config.NewOptions()))
			serve := func(method, path, body string) *httptest.ResponseRecorder {
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))

				return rec
			}

			serve(http.MethodPost, connPath, created)

			rec := serve(tt.method, tt.path, tt.body)
			if rec.Code != http.StatusNotImplemented || !strings.Contains(rec.Body.String(), "UNIMPLEMENTED") {
				t.Errorf("%s %s = %d %s, want 501 UNIMPLEMENTED", tt.method, tt.path, rec.Code, rec.Body)
			}

			if got := connectionCount(t, h); got != 1 {
				t.Errorf("got %d connections, want 1", got)
			}
		})
	}
}
