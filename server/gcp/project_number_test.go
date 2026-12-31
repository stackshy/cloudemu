package gcp_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestProjectNumberInPath: a project number finds what the project ID made, and
// the other way round.
func TestProjectNumberInPath(t *testing.T) {
	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	ts := httptest.NewServer(gcpserver.New(gcpserver.DriversFrom(cloud)))
	t.Cleanup(ts.Close)

	number := cloud.ResourceManager.NumberForID("demo")
	if number == "" {
		t.Fatal("demo has no project number")
	}

	if code, body := do(t, ts, http.MethodPut, "/v1/projects/demo/topics/by-id", "{}"); code != http.StatusOK {
		t.Fatalf("create by id: %d %s", code, body)
	}

	if code, body := do(t, ts, http.MethodPut, "/v1/projects/"+number+"/topics/by-number", "{}"); code != http.StatusOK {
		t.Fatalf("create by number: %d %s", code, body)
	}

	for _, path := range []string{
		"/v1/projects/" + number + "/topics/by-id",
		"/v1/projects/demo/topics/by-number",
		"/storage/v1/b?project=" + number,
		"/v1/projects/" + number + ":getAncestry",
	} {
		method := http.MethodGet
		if strings.HasSuffix(path, ":getAncestry") {
			method = http.MethodPost
		}

		if code, body := do(t, ts, method, path, ""); code != http.StatusOK {
			t.Errorf("%s %s: %d %s", method, path, code, body)
		}
	}

	if code, body := do(t, ts, http.MethodGet, "/v1/projects/999999999999/topics/by-id", ""); code == http.StatusOK {
		t.Errorf("unknown project number: %d %s, want a refusal", code, body)
	}
}
