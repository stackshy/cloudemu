package gcs_test

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestGCSBadPredefinedACLWritesNothing proves a bad predefinedAcl or
// destinationPredefinedAcl fails insert, copy, rewrite and compose before any
// object is created.
func TestGCSBadPredefinedACLWritesNothing(t *testing.T) {
	cloudP := cloudemu.NewGCP(config.WithGCPProjects("p1", "p", "p-a", "p-b"))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{Storage: cloudP.GCS}))

	t.Cleanup(ts.Close)

	do := func(method, path, body string) int {
		req, err := http.NewRequestWithContext(t.Context(), method, ts.URL+path, bytes.NewBufferString(body))
		if err != nil {
			t.Fatal(err)
		}

		req.Header.Set("Content-Type", "application/json")

		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}

		defer resp.Body.Close()

		return resp.StatusCode
	}

	if code := do(http.MethodPost, "/storage/v1/b?project=p", `{"name":"pre-acl"}`); code != http.StatusOK {
		t.Fatalf("create bucket: %d", code)
	}

	if code := do(http.MethodPost, "/upload/storage/v1/b/pre-acl/o?uploadType=media&name=src", "data"); code != http.StatusOK {
		t.Fatalf("upload: %d", code)
	}

	cases := []struct{ method, path, body string }{
		{http.MethodPost, "/storage/v1/b/pre-acl/o/src/copyTo/b/pre-acl/o/dst-copy?destinationPredefinedAcl=bogus", ""},
		{http.MethodPost, "/storage/v1/b/pre-acl/o/src/rewriteTo/b/pre-acl/o/dst-rewrite?destinationPredefinedAcl=bogus", ""},
		{http.MethodPost, "/storage/v1/b/pre-acl/o/dst-compose/compose?destinationPredefinedAcl=bogus", `{"sourceObjects":[{"name":"src"}]}`},
		{http.MethodPost, "/upload/storage/v1/b/pre-acl/o?uploadType=media&name=dst-insert&predefinedAcl=bogus", "x"},
	}

	for _, c := range cases {
		if code := do(c.method, c.path, c.body); code != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400", c.path, code)
		}
	}

	for _, name := range []string{"dst-copy", "dst-rewrite", "dst-compose", "dst-insert"} {
		if code := do(http.MethodGet, "/storage/v1/b/pre-acl/o/"+name, ""); code != http.StatusNotFound {
			t.Errorf("object %s exists after a rejected request (GET = %d)", name, code)
		}
	}
}
