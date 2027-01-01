package alloydb_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"google.golang.org/api/alloydb/v1"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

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
	for _, f := range got.SupportedDatabaseFlags {
		byName[f.FlagName] = f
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
		page, err := svc.Projects.Locations.SupportedDatabaseFlags.List(parent).PageSize(2).PageToken(token).Do()
		if err != nil || len(page.SupportedDatabaseFlags) == 0 || len(page.SupportedDatabaseFlags) > 2 {
			t.Fatalf("page = %+v, %v", page, err)
		}

		for _, f := range page.SupportedDatabaseFlags {
			paged = append(paged, f.FlagName)
		}

		if token = page.NextPageToken; token == "" {
			break
		}
	}

	if len(paged) != len(byName) {
		t.Errorf("paged flags = %v, want all %d", paged, len(byName))
	}

	for path, want := range map[string]int{"/unknown": http.StatusNotFound, "?scope=CONNECTION_POOL": http.StatusNotImplemented} {
		resp, err := http.Get(ts.URL + "/v1/" + parent + "/supportedDatabaseFlags" + path)
		if err != nil {
			t.Fatal(err)
		}

		_ = resp.Body.Close()

		if resp.StatusCode != want {
			t.Errorf("GET %s = %d, want %d", path, resp.StatusCode, want)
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

	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	if err != nil || resp.StatusCode != http.StatusMethodNotAllowed || !strings.Contains(string(body), "METHOD_NOT_ALLOWED") {
		t.Errorf("POST = %d %s %v, want 405 METHOD_NOT_ALLOWED", resp.StatusCode, body, err)
	}

	if _, err := svc.Projects.Locations.SupportedDatabaseFlags.List("projects/ghost/locations/us-central1").Do(); err == nil {
		t.Error("list in a missing project: no error")
	}
}
