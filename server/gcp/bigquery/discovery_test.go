package bigquery_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestDiscoveryDocument covers the document the bq tool loads before its first
// call. Cloud Storage is served too, because it claims every /{bucket}/{object}
// path no other handler takes.
func TestDiscoveryDocument(t *testing.T) {
	cloud := cloudemu.NewGCP(config.WithClock(testClock()))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{BigQuery: cloud.BigQuery, Storage: cloud.GCS}))
	t.Cleanup(ts.Close)

	doc := mustDo(t, ts, http.MethodGet, "/$discovery/rest?version=v2", "")
	checkDiscoveryDocument(t, doc, ts.URL)

	// The document of another API or version is not BigQuery's to serve.
	for _, path := range []string{
		"/$discovery/rest?version=v1",
		"/$discovery/rest",
		"/run.googleapis.com/$discovery/rest?version=v2",
	} {
		if status := rawStatus(t, ts, http.MethodGet, path, ""); status != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, status)
		}
	}

	// Discovery is read only, and BigQuery declines a POST, so Cloud Storage
	// rejects it.
	status, contentType, body := rawResponse(t, ts, http.MethodPost, "/$discovery/rest?version=v2", "{}")
	if status != http.StatusMethodNotAllowed || contentType != "application/xml" ||
		!strings.Contains(body, "<Code>MethodNotAllowed</Code><Message>method not allowed</Message>") {
		t.Errorf("POST of the discovery path = %d %s %q", status, contentType, body)
	}

	callFromDocument(t, ts, doc)
}

// callFromDocument does what a discovery client does: it builds the URL of
// datasets.list from the document, for the global and each regional endpoint,
// and sends it.
func callFromDocument(t *testing.T, ts *httptest.Server, doc map[string]any) {
	t.Helper()

	mustDo(t, ts, http.MethodPost, datasetsPath(), `{"datasetReference":{"datasetId":"found"}}`)

	list := doc
	for _, key := range []string{"resources", "datasets", "methods", "list"} {
		list, _ = list[key].(map[string]any)
	}

	method, _ := list["httpMethod"].(string)
	path, _ := list["path"].(string)
	servicePath, _ := doc["servicePath"].(string)
	path = servicePath + strings.Replace(path, "{+projectId}", wireProject, 1)

	roots := []any{doc["rootUrl"], doc["mtlsRootUrl"]}
	endpoints, _ := doc["endpoints"].([]any)

	for _, item := range endpoints {
		endpoint, _ := item.(map[string]any)
		roots = append(roots, endpoint["endpointUrl"])
	}

	for _, root := range roots {
		url, _ := root.(string)
		url += path

		if !strings.HasPrefix(url, ts.URL+"/") {
			t.Fatalf("the document sends datasets.list to %s, want this server", url)
		}

		ids, _ := listIDs(t, ts, strings.TrimPrefix(url, ts.URL), "datasets")
		if method != http.MethodGet || !slices.Equal(ids, []string{"found"}) {
			t.Fatalf("%s %s listed %v, want GET to list found", method, url, ids)
		}
	}
}

func checkDiscoveryDocument(t *testing.T, doc map[string]any, host string) {
	t.Helper()

	if doc["id"] != "bigquery:v2" || doc["kind"] != "discovery#restDescription" {
		t.Fatalf("id = %v, kind = %v, want the BigQuery v2 document", doc["id"], doc["kind"])
	}

	// A client sends its calls to these URLs, so they must name this server.
	for field, want := range map[string]string{
		"rootUrl":     host + "/",
		"mtlsRootUrl": host + "/",
		"baseUrl":     host + "/bigquery/v2/",
		"servicePath": "bigquery/v2/",
	} {
		if doc[field] != want {
			t.Errorf("%s = %v, want %s", field, doc[field], want)
		}
	}

	endpoints, _ := doc["endpoints"].([]any)
	if len(endpoints) == 0 {
		t.Fatal("missing regional endpoints")
	}

	for _, item := range endpoints {
		endpoint, _ := item.(map[string]any)
		if endpoint["endpointUrl"] != host+"/" {
			t.Errorf("endpoint for %v = %v, want %s/", endpoint["location"], endpoint["endpointUrl"], host)
		}
	}

	resources, _ := doc["resources"].(map[string]any)
	for _, name := range []string{"datasets", "tables"} {
		if resources[name] == nil {
			t.Errorf("the document has no %s resource", name)
		}
	}
}

// rawStatus sends a request and returns only its status code, because a path
// BigQuery declines may be answered by Cloud Storage with an XML error.
func rawStatus(t *testing.T, ts *httptest.Server, method, path, body string) int {
	t.Helper()

	status, _, _ := rawResponse(t, ts, method, path, body)

	return status
}

// rawResponse sends a request and returns the status, content type and body.
func rawResponse(t *testing.T, ts *httptest.Server, method, path, body string) (status int, contentType, answer string) {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), method, ts.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}

	return resp.StatusCode, resp.Header.Get("Content-Type"), string(raw)
}

// TestDiscoveryDocumentAPIHint covers requests that name an API by path alias
// or Host header: BigQuery answers only the ones that name BigQuery or no API.
func TestDiscoveryDocumentAPIHint(t *testing.T) {
	cloud := cloudemu.NewGCP(config.WithClock(testClock()))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{BigQuery: cloud.BigQuery, Storage: cloud.GCS}))
	t.Cleanup(ts.Close)

	for _, tc := range []struct {
		host, alias string
		served      bool
	}{
		{"", "", true},
		{"", "/bigquery.googleapis.com", true},
		{"", "/BigQuery.googleapis.com", true},
		{"", "/bigquery.mtls.googleapis.com", true},
		{"", "/us-east4-bigquery.googleapis.com", true},
		{"", "/bigquery.us-east4.rep.googleapis.com", true},
		{"bigquery.googleapis.com", "", true},
		{"bigquery.googleapis.com:443", "", true},
		{"bigquery.localhost:4569", "", true},
		{"gcp.localhost:4569", "", true}, // a name of this machine, not of an API
		{"cloudfunctions.googleapis.com", "/bigquery.googleapis.com", true},
		{"", "/cloudfunctions.googleapis.com", false},
		{"", "/run.googleapis.com", false},
		{"", "/us-east4-cloudfunctions.googleapis.com", false},
		{"", "/logging.us-east4.rep.googleapis.com", false},
		{"cloudfunctions.googleapis.com", "", false},
		{"cloudfunctions.mtls.googleapis.com:443", "", false},
		{"run.googleapis.com", "", false},
		{"run.localhost:4569", "", false},
		{"bigquery.googleapis.com", "/cloudfunctions.googleapis.com", false},
	} {
		t.Run(tc.host+tc.alias, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodGet, ts.URL+tc.alias+"/$discovery/rest?version=v2", http.NoBody)
			if err != nil {
				t.Fatal(err)
			}

			if tc.host != "" {
				req.Host = tc.host
			}

			resp, err := ts.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()

			want := http.StatusNotFound
			if tc.served {
				want = http.StatusOK
			}

			if resp.StatusCode != want {
				t.Fatalf("status = %d, want %d", resp.StatusCode, want)
			}

			if tc.served {
				var doc map[string]any
				if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
					t.Fatal(err)
				}

				checkDiscoveryDocument(t, doc, "http://"+req.Host)
			}
		})
	}
}
