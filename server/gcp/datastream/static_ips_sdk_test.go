package datastream_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"google.golang.org/api/datastream/v1"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestSDKFetchStaticIPs is what the google_datastream_static_ips data source
// reads.
func TestSDKFetchStaticIPs(t *testing.T) {
	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	ts := httptest.NewServer(gcpserver.New(gcpserver.DriversFrom(cloud)))
	t.Cleanup(ts.Close)

	svc, err := datastream.NewService(context.Background(), option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	got, err := svc.Projects.Locations.FetchStaticIps("projects/demo/locations/us-central1").Do()
	if err != nil || len(got.StaticIps) == 0 {
		t.Fatalf("fetchStaticIps = %+v, %v; want addresses", got, err)
	}

	first, err := svc.Projects.Locations.FetchStaticIps("projects/demo/locations/us-central1").PageSize(1).Do()
	if err != nil || len(first.StaticIps) != 1 || first.NextPageToken == "" {
		t.Fatalf("first page = %+v, %v", first, err)
	}

	second, err := svc.Projects.Locations.FetchStaticIps("projects/demo/locations/us-central1").
		PageSize(1).PageToken(first.NextPageToken).Do()
	if err != nil || len(second.StaticIps) != 1 || second.StaticIps[0] != got.StaticIps[1] {
		t.Errorf("second page = %+v, %v", second, err)
	}

	if _, err := svc.Projects.Locations.FetchStaticIps("projects/ghost/locations/us-central1").Do(); err == nil {
		t.Error("fetchStaticIps of a missing project: no error")
	}
}
