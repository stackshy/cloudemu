package alloydb_test

import (
	"context"
	"net/http/httptest"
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

	for _, f := range got.SupportedDatabaseFlags {
		if f.FlagName == "max_connections" && (f.IntegerRestrictions == nil || f.IntegerRestrictions.MaxValue == 0) {
			t.Errorf("max_connections = %+v, want integer limits", f)
		}
	}

	if _, err := svc.Projects.Locations.SupportedDatabaseFlags.List("projects/ghost/locations/us-central1").Do(); err == nil {
		t.Error("list in a missing project: no error")
	}
}
