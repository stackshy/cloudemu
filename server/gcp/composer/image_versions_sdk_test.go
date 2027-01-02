package composer_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"google.golang.org/api/composer/v1"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestSDKListImageVersions is what the google_composer_image_versions data
// source reads.
func TestSDKListImageVersions(t *testing.T) {
	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	ts := httptest.NewServer(gcpserver.New(gcpserver.DriversFrom(cloud)))
	t.Cleanup(ts.Close)

	svc, err := composer.NewService(context.Background(), option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	got, err := svc.Projects.Locations.ImageVersions.List("projects/demo/locations/us-central1").Do()
	if err != nil || len(got.ImageVersions) == 0 || !got.ImageVersions[0].IsDefault {
		t.Fatalf("imageVersions = %+v, %v; want the default first", got, err)
	}

	first, err := svc.Projects.Locations.ImageVersions.List("projects/demo/locations/us-central1").PageSize(1).Do()
	if err != nil || len(first.ImageVersions) != 1 || first.NextPageToken == "" {
		t.Fatalf("first page = %+v, %v", first, err)
	}

	second, err := svc.Projects.Locations.ImageVersions.List("projects/demo/locations/us-central1").
		PageSize(1).PageToken(first.NextPageToken).Do()
	if err != nil || len(second.ImageVersions) != 1 ||
		second.ImageVersions[0].ImageVersionId != got.ImageVersions[1].ImageVersionId {
		t.Errorf("second page = %+v, %v", second, err)
	}

	if _, err := svc.Projects.Locations.ImageVersions.List("projects/ghost/locations/us-central1").Do(); err == nil {
		t.Error("list in a missing project: no error")
	}
}
