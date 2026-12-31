package gcs_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"cloud.google.com/go/storage"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestSDKProjectServiceAccount is what the
// google_storage_project_service_account data source reads.
func TestSDKProjectServiceAccount(t *testing.T) {
	ctx := context.Background()
	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	ts := httptest.NewServer(gcpserver.New(gcpserver.DriversFrom(cloud)))
	t.Cleanup(ts.Close)

	client, err := storage.NewClient(ctx, option.WithEndpoint(ts.URL+"/storage/v1/"), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = client.Close() })

	want := "service-" + cloud.ResourceManager.NumberForID("demo") + "@gs-project-accounts.iam.gserviceaccount.com"

	got, err := client.ServiceAccount(ctx, "demo")
	if err != nil || got != want {
		t.Errorf("ServiceAccount = %q, %v; want %q", got, err, want)
	}

	if _, err := client.ServiceAccount(ctx, "ghost-project"); err == nil {
		t.Error("ServiceAccount of a missing project: no error")
	}
}
