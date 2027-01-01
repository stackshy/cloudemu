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

	if code, body := do(t, ts, http.MethodPost, "/storage/v1/b?project=demo", `{"name":"numbered"}`); code != http.StatusOK {
		t.Fatalf("create bucket: %d %s", code, body)
	}

	for path, want := range map[string]string{
		"/v1/projects/" + number + "/topics/by-id": `"name":"projects/demo/topics/by-id"`,
		"/v1/projects/demo/topics/by-number":       `"name":"projects/demo/topics/by-number"`,
		"/storage/v1/b?project=" + number:          `"name":"numbered"`,
		"/v1/projects/" + number + ":getAncestry":  `"id":"demo"`,
	} {
		method := http.MethodGet
		if strings.HasSuffix(path, ":getAncestry") {
			method = http.MethodPost
		}

		code, body := do(t, ts, method, path, "")
		if code != http.StatusOK || !strings.Contains(strings.ReplaceAll(body, `": `, `":`), want) {
			t.Errorf("%s %s: %d %s, want %s", method, path, code, body, want)
		}
	}

	if code, body := do(t, ts, http.MethodGet, "/v1/projects/999999999999/topics/by-id", ""); code == http.StatusOK {
		t.Errorf("unknown project number: %d %s, want a refusal", code, body)
	}
}
