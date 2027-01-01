package alloydb_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"google.golang.org/api/alloydb/v1"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// errorStatus closes the response and returns the status in its error body.
func errorStatus(t *testing.T, resp *http.Response) string {
	t.Helper()

	defer func() { _ = resp.Body.Close() }()

	var out struct {
		Error struct {
			Code   int    `json:"code"`
			Status string `json:"status"`
		} `json:"error"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || out.Error.Code != resp.StatusCode {
		t.Errorf("error body = %+v, %v; want code %d", out, err, resp.StatusCode)
	}

	return out.Error.Status
}

// TestSDKSupportedDatabaseFlags is what the
// google_alloydb_supported_database_flags data source reads.
func TestSDKSupportedDatabaseFlags(t *testing.T) {
	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	ts := httptest.NewServer(gcpserver.New(gcpserver.DriversFrom(cloud)))
	t.Cleanup(ts.Close)

	svc, err := alloydb.NewService(context.Background(), option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	got, err := svc.Projects.Locations.SupportedDatabaseFlags.List("projects/demo/locations/us-central1").Do()
	if err != nil || len(got.SupportedDatabaseFlags) == 0 {
		t.Fatalf("supportedDatabaseFlags = %+v, %v", got, err)
	}

	byName := map[string]*alloydb.SupportedDatabaseFlag{}

	var all []string

	for _, f := range got.SupportedDatabaseFlags {
		byName[f.FlagName] = f
		all = append(all, f.FlagName)
	}

	if f := byName["max_connections"]; f == nil || f.IntegerRestrictions == nil || f.IntegerRestrictions.MaxValue == 0 {
		t.Errorf("max_connections = %+v, want integer limits", f)
	}

	if f := byName["alloydb.iam_authentication"]; f == nil || !f.RequiresDbRestart {
		t.Errorf("alloydb.iam_authentication = %+v, want a restart", f)
	}

	const parent = "projects/demo/locations/us-central1"

	var paged []string

	for token := ""; ; {
		page, err := svc.Projects.Locations.SupportedDatabaseFlags.List(parent).PageSize(1).PageToken(token).Do()
		if err != nil || len(page.SupportedDatabaseFlags) != 1 {
			t.Fatalf("page = %+v, %v", page, err)
		}

		for _, f := range page.SupportedDatabaseFlags {
			paged = append(paged, f.FlagName)
		}

		if token = page.NextPageToken; token == "" {
			break
		}
	}

	if !slices.Equal(paged, all) || len(byName) != len(all) {
		t.Errorf("paged flags = %v, want each of %v once", paged, all)
	}

	for path, want := range map[string]struct {
		code   int
		status string
	}{
		"/unknown":               {http.StatusNotFound, "NOT_FOUND"},
		"?scope=CONNECTION_POOL": {http.StatusNotImplemented, "UNIMPLEMENTED"},
	} {
		resp, err := http.Get(ts.URL + "/v1/" + parent + "/supportedDatabaseFlags" + path)
		if err != nil {
			t.Fatal(err)
		}

		if status := errorStatus(t, resp); resp.StatusCode != want.code || status != want.status {
			t.Errorf("GET %s = %d %s, want %+v", path, resp.StatusCode, status, want)
		}
	}

	for _, f := range got.SupportedDatabaseFlags {
		if !slices.Contains(f.SupportedDbVersions, "POSTGRES_15") {
			t.Errorf("%s versions = %v, want the default one in them", f.FlagName, f.SupportedDbVersions)
		}
	}

	resp, err := http.Post(ts.URL+"/v1/projects/demo/locations/us-central1/supportedDatabaseFlags", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}

	if status := errorStatus(t, resp); resp.StatusCode != http.StatusMethodNotAllowed || status != "METHOD_NOT_ALLOWED" {
		t.Errorf("POST = %d %s, want 405 METHOD_NOT_ALLOWED", resp.StatusCode, status)
	}

	if _, err := svc.Projects.Locations.SupportedDatabaseFlags.List("projects/ghost/locations/us-central1").Do(); err == nil {
		t.Error("list in a missing project: no error")
	}
}
