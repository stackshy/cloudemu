package location_test

import (
	"context"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	loc "github.com/aws/aws-sdk-go-v2/service/location"
	loctypes "github.com/aws/aws-sdk-go-v2/service/location/types"
)

func requireValidation(t *testing.T, err error) {
	t.Helper()

	var ve *loctypes.ValidationException
	if !errors.As(err, &ve) {
		t.Fatalf("got %v, want ValidationException", err)
	}
}

func TestSDKInvalidInputRefused(t *testing.T) {
	c := newClient(t)
	ctx := context.Background()
	streets := &loctypes.MapConfiguration{Style: aws.String("VectorEsriStreets")}

	_, err := c.CreateMap(ctx, &loc.CreateMapInput{MapName: aws.String("bad name"), Configuration: streets})
	requireValidation(t, err)

	_, err = c.CreateMap(ctx, &loc.CreateMapInput{
		MapName: aws.String("m"), Configuration: &loctypes.MapConfiguration{Style: aws.String("NoSuchStyle")},
	})
	requireValidation(t, err)

	_, err = c.CreateMap(ctx, &loc.CreateMapInput{
		MapName: aws.String("m"), Configuration: streets, PricingPlan: "MobileAssetTracking",
	})
	requireValidation(t, err)

	_, err = c.CreatePlaceIndex(ctx, &loc.CreatePlaceIndexInput{IndexName: aws.String("i"), DataSource: aws.String("HERE")})
	requireValidation(t, err)

	_, err = c.CreateTracker(ctx, &loc.CreateTrackerInput{TrackerName: aws.String("t"), PositionFiltering: "Bogus"})
	requireValidation(t, err)

	_, err = c.DescribeMap(ctx, &loc.DescribeMapInput{MapName: aws.String("bad name")})
	requireValidation(t, err)

	maps, err := c.ListMaps(ctx, &loc.ListMapsInput{})
	if err != nil || len(maps.Entries) != 0 {
		t.Fatalf("maps after refused creates: %v, %v", maps, err)
	}
}

func TestSDKPricingPlanAlwaysRequestBased(t *testing.T) {
	c := newClient(t)
	ctx := context.Background()
	want := loctypes.PricingPlan("RequestBasedUsage")
	name := aws.String("res")

	must := func(err error) {
		t.Helper()

		if err != nil {
			t.Fatal(err)
		}
	}
	check := func(what string, got loctypes.PricingPlan) {
		t.Helper()

		if got != want {
			t.Errorf("%s PricingPlan = %q, want %q", what, got, want)
		}
	}
	checkSource := func(what string, got *string) {
		t.Helper()

		if got == nil || *got != "" {
			t.Errorf("%s PricingPlanDataSource = %v, want an empty string", what, got)
		}
	}

	_, err := c.CreateMap(ctx, &loc.CreateMapInput{
		MapName: name, Configuration: &loctypes.MapConfiguration{Style: aws.String("VectorEsriStreets")},
	})
	must(err)

	_, err = c.CreatePlaceIndex(ctx, &loc.CreatePlaceIndexInput{IndexName: name, DataSource: aws.String("Here")})
	must(err)

	_, err = c.CreateRouteCalculator(ctx, &loc.CreateRouteCalculatorInput{CalculatorName: name, DataSource: aws.String("Here")})
	must(err)

	_, err = c.CreateGeofenceCollection(ctx, &loc.CreateGeofenceCollectionInput{
		CollectionName: name, PricingPlanDataSource: aws.String("Esri"),
	})
	must(err)

	_, err = c.CreateTracker(ctx, &loc.CreateTrackerInput{TrackerName: name, PricingPlanDataSource: aws.String("Esri")})
	must(err)

	m, err := c.DescribeMap(ctx, &loc.DescribeMapInput{MapName: name})
	must(err)
	check("DescribeMap", m.PricingPlan)

	i, err := c.DescribePlaceIndex(ctx, &loc.DescribePlaceIndexInput{IndexName: name})
	must(err)
	check("DescribePlaceIndex", i.PricingPlan)

	r, err := c.DescribeRouteCalculator(ctx, &loc.DescribeRouteCalculatorInput{CalculatorName: name})
	must(err)
	check("DescribeRouteCalculator", r.PricingPlan)

	g, err := c.DescribeGeofenceCollection(ctx, &loc.DescribeGeofenceCollectionInput{CollectionName: name})
	must(err)
	check("DescribeGeofenceCollection", g.PricingPlan)
	checkSource("DescribeGeofenceCollection", g.PricingPlanDataSource)

	tr, err := c.DescribeTracker(ctx, &loc.DescribeTrackerInput{TrackerName: name})
	must(err)
	check("DescribeTracker", tr.PricingPlan)
	checkSource("DescribeTracker", tr.PricingPlanDataSource)

	ms, err := c.ListMaps(ctx, &loc.ListMapsInput{})
	must(err)
	check("ListMaps", ms.Entries[0].PricingPlan)

	is, err := c.ListPlaceIndexes(ctx, &loc.ListPlaceIndexesInput{})
	must(err)
	check("ListPlaceIndexes", is.Entries[0].PricingPlan)

	rs, err := c.ListRouteCalculators(ctx, &loc.ListRouteCalculatorsInput{})
	must(err)
	check("ListRouteCalculators", rs.Entries[0].PricingPlan)

	gs, err := c.ListGeofenceCollections(ctx, &loc.ListGeofenceCollectionsInput{})
	must(err)
	check("ListGeofenceCollections", gs.Entries[0].PricingPlan)
	checkSource("ListGeofenceCollections", gs.Entries[0].PricingPlanDataSource)

	ts, err := c.ListTrackers(ctx, &loc.ListTrackersInput{})
	must(err)
	check("ListTrackers", ts.Entries[0].PricingPlan)
	checkSource("ListTrackers", ts.Entries[0].PricingPlanDataSource)
}
