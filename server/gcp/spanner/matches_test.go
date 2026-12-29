package spanner

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	spannerprovider "github.com/stackshy/cloudemu/v2/providers/gcp/spanner"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	spdriver "github.com/stackshy/cloudemu/v2/services/spanner/driver"
)

func newHandlerWithInstance(t *testing.T) *Handler {
	t.Helper()

	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	mock := spannerprovider.New(config.NewOptions(config.WithClock(fc), config.WithProjectID("p")),
		operations.New(fc, operations.Limits{}))

	if _, _, err := mock.CreateInstance(context.Background(), spdriver.CreateInstanceConfig{
		Name:        "projects/p/instances/known",
		Config:      "projects/p/instanceConfigs/regional-us-central1",
		DisplayName: "Known",
	}); err != nil {
		t.Fatalf("seed instance: %v", err)
	}

	return New(mock)
}

func req(method, path, body string) *http.Request {
	var r *http.Request
	if body != "" {
		r, _ = http.NewRequest(method, "http://x"+path, strings.NewReader(body))
	} else {
		r, _ = http.NewRequest(method, "http://x"+path, nil)
	}

	return r
}

func TestMatchesDisambiguation(t *testing.T) {
	h := newHandlerWithInstance(t)

	spannerBody := `{"instanceId":"orders","instance":{"config":"projects/p/instanceConfigs/x"}}`
	cloudsqlBody := `{"name":"orders","databaseVersion":"POSTGRES_15","settings":{"tier":"db-custom-2-8192"}}`

	cases := []struct {
		name   string
		method string
		path   string
		body   string
		want   bool
	}{
		{"list instances", http.MethodGet, "/v1/projects/p/instances", "", true},
		{"create with spanner body", http.MethodPost, "/v1/projects/p/instances", spannerBody, true},
		{"create with cloudsql body", http.MethodPost, "/v1/projects/p/instances", cloudsqlBody, false},
		{"get owned instance", http.MethodGet, "/v1/projects/p/instances/known", "", true},
		{"get unowned instance", http.MethodGet, "/v1/projects/p/instances/unknown", "", false},
		{"databases of owned", http.MethodGet, "/v1/projects/p/instances/known/databases", "", true},
		{"ddl of owned", http.MethodGet, "/v1/projects/p/instances/known/databases/d/ddl", "", true},
		{"operation of owned", http.MethodGet, "/v1/projects/p/instances/known/operations/op-1", "", true},
		{"databases of unowned", http.MethodGet, "/v1/projects/p/instances/unknown/databases", "", false},
		{"non-instances resource", http.MethodGet, "/v1/projects/p/topics", "", false},
		{"non-v1 path", http.MethodGet, "/sql/v1beta4/projects/p/instances", "", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := servetest.Claims(h, req(tc.method, tc.path, tc.body)); got != tc.want {
				t.Fatalf("claims(%s %s) = %v, want %v", tc.method, tc.path, got, tc.want)
			}
		})
	}
}

// TestSharedMatchesLeavesCloudSQLSubpaths: with Cloud SQL mounted alongside, a
// Spanner instance that shares a Cloud SQL instance's ID must not capture the
// paths only Cloud SQL serves.
func TestSharedMatchesLeavesCloudSQLSubpaths(t *testing.T) {
	h := newHandlerWithInstance(t)
	h.SetSharedPath()

	cases := []struct {
		method, path string
		want         bool
	}{
		{http.MethodGet, "/v1/projects/p/instances/known", true},
		{http.MethodGet, "/v1/projects/p/instances/known/databases", true},
		{http.MethodGet, "/v1/projects/p/instances/known/backups", true},
		{http.MethodGet, "/v1/projects/p/instances/known/operations/op-1", true},
		{http.MethodGet, "/v1/projects/p/instances/known/users", false},
		{http.MethodGet, "/v1/projects/p/instances/known/connectSettings", false},
		{http.MethodGet, "/v1/projects/p/instances/known/listServerCas", false},
		{http.MethodGet, "/v1/projects/p/instances/known/sslCerts", false},
		{http.MethodPost, "/v1/projects/p/instances/known/restart", false},
	}

	for _, tc := range cases {
		if got := servetest.Claims(h, req(tc.method, tc.path, "")); got != tc.want {
			t.Errorf("claims(%s %s) = %v, want %v", tc.method, tc.path, got, tc.want)
		}
	}
}

// TestMatchesRestoresBody verifies the create body-peek leaves the request body
// intact for a subsequent ServeHTTP (or a fall-through to Cloud SQL).
func TestMatchesRestoresBody(t *testing.T) {
	h := newHandlerWithInstance(t)
	body := `{"instanceId":"orders","instance":{"config":"c"}}`
	r := req(http.MethodPost, "/v1/projects/p/instances", body)

	if !servetest.Claims(h, r) {
		t.Fatalf("expected spanner create to match")
	}

	got, _ := io.ReadAll(r.Body)
	if string(got) != body {
		t.Fatalf("body not restored: got %q", string(got))
	}
}
