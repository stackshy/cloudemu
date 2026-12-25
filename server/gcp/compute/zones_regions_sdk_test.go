package compute_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	gcpcompute "cloud.google.com/go/compute/apiv1"
	"cloud.google.com/go/compute/apiv1/computepb"
	"github.com/googleapis/gax-go/v2/apierror"
	"google.golang.org/api/iterator"
	"google.golang.org/api/option"
)

func newSDKZonesRegionsClients(t *testing.T) (*gcpcompute.ZonesClient, *gcpcompute.RegionsClient) {
	t.Helper()

	ts := newMachineTypesTestServer(t)
	opts := []option.ClientOption{
		option.WithEndpoint(ts.URL),
		option.WithoutAuthentication(),
		option.WithHTTPClient(ts.Client()),
	}

	zones, err := gcpcompute.NewZonesRESTClient(context.Background(), opts...)
	if err != nil {
		t.Fatalf("NewZonesRESTClient: %v", err)
	}

	regions, err := gcpcompute.NewRegionsRESTClient(context.Background(), opts...)
	if err != nil {
		t.Fatalf("NewRegionsRESTClient: %v", err)
	}

	t.Cleanup(func() {
		_ = zones.Close()
		_ = regions.Close()
	})

	return zones, regions
}

func requireHTTPStatus(t *testing.T, err error, want int) {
	t.Helper()

	var ae *apierror.APIError
	if !errors.As(err, &ae) {
		t.Fatalf("err = %v, want an APIError", err)
	}

	if ae.HTTPCode() != want {
		t.Fatalf("HTTP code = %d, want %d (%v)", ae.HTTPCode(), want, err)
	}
}

func TestSDKZonesList(t *testing.T) {
	zones, _ := newSDKZonesRegionsClients(t)

	it := zones.List(context.Background(), &computepb.ListZonesRequest{Project: testProject})
	seen := map[string]*computepb.Zone{}

	for {
		z, err := it.Next()
		if errors.Is(err, iterator.Done) {
			break
		}

		if err != nil {
			t.Fatalf("Zones.List: %v", err)
		}

		seen[z.GetName()] = z
	}

	z := seen["us-central1-a"]
	if z == nil {
		t.Fatalf("us-central1-a missing from %d zones", len(seen))
	}

	if z.GetStatus() != "UP" || !strings.HasSuffix(z.GetRegion(), "/regions/us-central1") {
		t.Errorf("zone = %v", z)
	}

	if seen["europe-west1-b"] == nil || seen["asia-south1-c"] == nil {
		t.Error("expected zones from other regions")
	}
}

func TestSDKZonesListPagination(t *testing.T) {
	zones, _ := newSDKZonesRegionsClients(t)
	max := uint32(7)

	it := zones.List(context.Background(), &computepb.ListZonesRequest{Project: testProject, MaxResults: &max})
	pages := 0
	total := 0

	for {
		z, err := it.Next()
		if errors.Is(err, iterator.Done) {
			break
		}

		if err != nil {
			t.Fatalf("Zones.List: %v", err)
		}

		_ = z
		total++
	}

	pager := iterator.NewPager(zones.List(context.Background(), &computepb.ListZonesRequest{Project: testProject, MaxResults: &max}), 7, "")

	for {
		var page []*computepb.Zone

		token, err := pager.NextPage(&page)
		if err != nil {
			t.Fatalf("NextPage: %v", err)
		}

		pages++

		if len(page) > 7 {
			t.Fatalf("page size %d > 7", len(page))
		}

		if token == "" {
			break
		}
	}

	if pages < 2 || total < 100 {
		t.Fatalf("pages=%d total=%d, want paginated list of >100 zones", pages, total)
	}
}

func TestSDKZonesGetKnownAndUnknown(t *testing.T) {
	zones, _ := newSDKZonesRegionsClients(t)
	ctx := context.Background()

	z, err := zones.Get(ctx, &computepb.GetZoneRequest{Project: testProject, Zone: "us-central1-f"})
	if err != nil {
		t.Fatalf("Zones.Get: %v", err)
	}

	if z.GetName() != "us-central1-f" || z.GetStatus() != "UP" {
		t.Errorf("zone = %v", z)
	}

	// Regions launched more recently and published AI zones are in the catalog too.
	for _, name := range []string{
		"northamerica-south1-a", "europe-north2-b", "asia-southeast3-c",
		"us-central1-ai1a", "europe-west4-ai1a", "us-south1-ai1b",
	} {
		if _, err = zones.Get(ctx, &computepb.GetZoneRequest{Project: testProject, Zone: name}); err != nil {
			t.Errorf("Zones.Get(%s): %v", name, err)
		}
	}

	_, err = zones.Get(ctx, &computepb.GetZoneRequest{Project: testProject, Zone: "mars-1"})
	requireHTTPStatus(t, err, http.StatusNotFound)

	_, err = zones.Get(ctx, &computepb.GetZoneRequest{Project: testProject, Zone: "us-central1-z"})
	requireHTTPStatus(t, err, http.StatusNotFound)

	_, err = zones.Get(ctx, &computepb.GetZoneRequest{Project: testProject, Zone: "us-central1-ai9z"})
	requireHTTPStatus(t, err, http.StatusNotFound)
}

func TestSDKRegionsListGet(t *testing.T) {
	_, regions := newSDKZonesRegionsClients(t)
	ctx := context.Background()

	it := regions.List(ctx, &computepb.ListRegionsRequest{Project: testProject})
	names := map[string]bool{}

	for {
		r, err := it.Next()
		if errors.Is(err, iterator.Done) {
			break
		}

		if err != nil {
			t.Fatalf("Regions.List: %v", err)
		}

		names[r.GetName()] = true
	}

	if !names["us-central1"] || !names["europe-west1"] || len(names) < 30 {
		t.Fatalf("regions = %v", names)
	}

	r, err := regions.Get(ctx, &computepb.GetRegionRequest{Project: testProject, Region: "europe-west1"})
	if err != nil {
		t.Fatalf("Regions.Get: %v", err)
	}

	if r.GetStatus() != "UP" || len(r.GetZones()) != 3 || len(r.GetQuotas()) == 0 {
		t.Errorf("region = %v", r)
	}

	_, err = regions.Get(ctx, &computepb.GetRegionRequest{Project: testProject, Region: "mars"})
	requireHTTPStatus(t, err, http.StatusNotFound)
}

func TestSDKRegionsListPagination(t *testing.T) {
	_, regions := newSDKZonesRegionsClients(t)
	max := uint32(10)

	pager := iterator.NewPager(regions.List(context.Background(), &computepb.ListRegionsRequest{Project: testProject, MaxResults: &max}), 10, "")
	pages := 0

	for {
		var page []*computepb.Region

		token, err := pager.NextPage(&page)
		if err != nil {
			t.Fatalf("NextPage: %v", err)
		}

		pages++

		if token == "" {
			break
		}
	}

	if pages < 3 {
		t.Fatalf("pages = %d, want >= 3", pages)
	}
}
