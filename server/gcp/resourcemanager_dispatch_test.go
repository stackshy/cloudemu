package gcp_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestResourceManagerDoesNotShadowOtherServices drives requests through the
// assembled server: Resource Manager registers first, so other services that
// share /v1/projects/ and /v1/operations/ must still answer their own traffic.
func TestResourceManagerDoesNotShadowOtherServices(t *testing.T) {
	srv := gcpserver.New(gcpserver.DriversFrom(cloudemu.NewGCP()))

	do := func(method, path, body string) (int, string) {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")

		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)

		return rec.Code, rec.Body.String()
	}

	if code, body := do(http.MethodPost, "/v1/projects", `{"projectId":"dispatch-proj"}`); code != http.StatusOK {
		t.Fatalf("create project = %d %s", code, body)
	}

	cases := []struct {
		name, method, path, body string
		code                     int
		contains                 string
	}{
		{"bucket in created project", http.MethodPost, "/storage/v1/b?project=dispatch-proj", `{"name":"dispatch-bkt"}`, 200, `"dispatch-bkt"`},
		{"get bucket", http.MethodGet, "/storage/v1/b/dispatch-bkt", "", 200, `"dispatch-bkt"`},
		{"topic", http.MethodPut, "/v1/projects/dispatch-proj/topics/t1-id", `{}`, 200, "t1-id"},
		{"function operation stays Cloud Functions", http.MethodGet, "/v1/operations/op-x", "", 404, ""},
		{"unknown pc operation is Resource Manager 404", http.MethodGet, "/v1/operations/pc.7", "", 404, "pc.7"},
		{"project reads", http.MethodGet, "/v1/projects/dispatch-proj", "", 200, `"lifecycleState":"ACTIVE"`},
		{"unknown project reads ACTIVE", http.MethodGet, "/v1/projects/nobody-made-me", "", 200, `"lifecycleState":"ACTIVE"`},
	}

	for _, c := range cases {
		code, body := do(c.method, c.path, c.body)
		if code != c.code || !strings.Contains(body, c.contains) {
			t.Errorf("%s: %s %s = %d %s, want %d containing %q", c.name, c.method, c.path, code, body, c.code, c.contains)
		}
	}
}
