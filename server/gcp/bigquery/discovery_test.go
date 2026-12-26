package bigquery_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	cloudemu "github.com/stackshy/cloudemu/v2"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestDiscoveryDocument covers the document the bq tool loads before its first
// call. Cloud Storage is served too, because it claims every /{bucket}/{object}
// path no other handler takes.
func TestDiscoveryDocument(t *testing.T) {
	cloud := cloudemu.NewGCP()
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{BigQuery: cloud.BigQuery, Storage: cloud.GCS}))
	t.Cleanup(ts.Close)

	doc := mustDo(t, ts, http.MethodGet, "/$discovery/rest?version=v2", "")
	if doc["id"] != "bigquery:v2" || doc["kind"] != "discovery#restDescription" {
		t.Fatalf("id = %v, kind = %v, want the BigQuery v2 document", doc["id"], doc["kind"])
	}

	// A client sends its calls to these URLs, so they must name this server.
	for field, want := range map[string]string{
		"rootUrl":     ts.URL + "/",
		"mtlsRootUrl": ts.URL + "/",
		"baseUrl":     ts.URL + "/bigquery/v2/",
		"servicePath": "bigquery/v2/",
	} {
		if doc[field] != want {
			t.Errorf("%s = %v, want %s", field, doc[field], want)
		}
	}

	resources, _ := doc["resources"].(map[string]any)
	for _, name := range []string{"datasets", "tables"} {
		if resources[name] == nil {
			t.Errorf("the document has no %s resource", name)
		}
	}

	// The document of another API or version is not BigQuery's to serve.
	for _, path := range []string{
		"/$discovery/rest?version=v1",
		"/$discovery/rest",
		"/run.googleapis.com/$discovery/rest?version=v2",
	} {
		if status, out := do(t, ts, http.MethodGet, path, ""); status != http.StatusNotFound {
			t.Errorf("GET %s = %d (id %v), want 404", path, status, out["id"])
		}
	}

	if status, _ := do(t, ts, http.MethodPost, "/$discovery/rest?version=v2", "{}"); status == http.StatusOK {
		t.Error("POST of the discovery path succeeded")
	}

	mustDo(t, ts, http.MethodGet, strings.TrimPrefix(doc["baseUrl"].(string), ts.URL)+"projects/p/datasets", "")
}
