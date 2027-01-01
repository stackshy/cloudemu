package gcp_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestProjectNumberInObjectName: an object name that looks like a project path
// is stored and read as written, and a signed URL is not rewritten.
func TestProjectNumberInObjectName(t *testing.T) {
	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	ts := httptest.NewServer(gcpserver.New(gcpserver.DriversFrom(cloud)))
	t.Cleanup(ts.Close)

	number := cloud.ResourceManager.NumberForID("demo")
	name := "v1/projects/" + number + "/x"

	if code, body := do(t, ts, http.MethodPost, "/storage/v1/b?project=demo", `{"name":"names"}`); code != http.StatusOK {
		t.Fatalf("create bucket: %d %s", code, body)
	}

	upload := "/upload/storage/v1/b/names/o?uploadType=media&name=" + url.QueryEscape(name)
	if code, body := do(t, ts, http.MethodPost, upload, "content"); code != http.StatusOK {
		t.Fatalf("upload: %d %s", code, body)
	}

	for _, path := range []string{
		"/storage/v1/b/names/o/" + url.PathEscape(name) + "?alt=media",
		"/storage/v1/b/names/o/" + name + "?alt=media",
		"/names/" + name,
	} {
		if code, body := do(t, ts, http.MethodGet, path, ""); code != http.StatusOK || body != "content" {
			t.Errorf("GET %s: %d %s", path, code, body)
		}
	}

	_, list := do(t, ts, http.MethodGet, "/storage/v1/b/names/o", "")
	if !strings.Contains(list, `"name":"`+name+`"`) {
		t.Errorf("list = %s, want the object name %s unchanged", list, name)
	}

	signed := "/v1/projects/" + number + "/topics/none?X-Goog-Signature=abc"
	if _, body := do(t, ts, http.MethodGet, signed, ""); strings.Contains(body, "projects/demo/") {
		t.Errorf("signed request was rewritten: %s", body)
	}
}
