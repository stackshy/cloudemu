package location_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/aws/location"
	"github.com/stackshy/cloudemu/v2/services/location/driver"
)

func requireException(t *testing.T, err error, want string) {
	t.Helper()

	var apiErr *cerrors.Error
	if !errors.As(err, &apiErr) || apiErr.Reason != want {
		t.Fatalf("got %v, want %s", err, want)
	}
}

func requireEmpty(t *testing.T, m *location.Mock) {
	t.Helper()

	raw, err := snapshottest.Take(context.Background(), m, snapshot.Options{})
	requireNoError(t, err)

	if string(raw.State) != "{}" {
		t.Fatalf("refused request left state behind: %s", raw.State)
	}
}

// creators creates each resource type with otherwise valid input.
func creators(m *location.Mock) map[string]func(name, plan string) error {
	ctx := context.Background()

	return map[string]func(name, plan string) error{
		"map": func(name, plan string) error {
			_, err := m.CreateMap(ctx, &driver.CreateMapInput{
				MapName: name, PricingPlan: plan, Configuration: driver.MapConfiguration{Style: "VectorEsriStreets"},
			})

			return err
		},
		"place index": func(name, plan string) error {
			_, err := m.CreatePlaceIndex(ctx, &driver.CreatePlaceIndexInput{
				IndexName: name, PricingPlan: plan, DataSource: "Esri",
			})

			return err
		},
		"route calculator": func(name, plan string) error {
			_, err := m.CreateRouteCalculator(ctx, &driver.CreateRouteCalculatorInput{
				CalculatorName: name, PricingPlan: plan, DataSource: "Esri",
			})

			return err
		},
		"geofence collection": func(name, plan string) error {
			_, err := m.CreateGeofenceCollection(ctx, &driver.CreateGeofenceCollectionInput{
				CollectionName: name, PricingPlan: plan,
			})

			return err
		},
		"tracker": func(name, plan string) error {
			_, err := m.CreateTracker(ctx, &driver.CreateTrackerInput{TrackerName: name, PricingPlan: plan})

			return err
		},
	}
}

func TestCreateValidatesResourceName(t *testing.T) {
	bad := []string{"", "has space", "a/b", "a:b", "caf\u00e9", "name\n", strings.Repeat("a", 101)}
	good := []string{"a", "-._", "Example_Map-1.0", strings.Repeat("a", 100)}

	for kind := range creators(newMock(nil)) {
		t.Run(kind, func(t *testing.T) {
			m := newMock(nil)
			create := creators(m)[kind]

			for _, name := range bad {
				requireException(t, create(name, ""), driver.ExValidation)
			}

			requireEmpty(t, m)

			for _, name := range good {
				requireNoError(t, create(name, ""))
			}
		})
	}
}

func TestCreateValidatesPricingPlan(t *testing.T) {
	for kind := range creators(newMock(nil)) {
		t.Run(kind, func(t *testing.T) {
			m := newMock(nil)
			create := creators(m)[kind]

			for _, plan := range []string{"MobileAssetTracking", "MobileAssetManagement", "requestbasedusage"} {
				requireException(t, create("res", plan), driver.ExValidation)
			}

			requireEmpty(t, m)
			requireNoError(t, create("res", "RequestBasedUsage"))
		})
	}
}

func TestCreateValidatesDataSource(t *testing.T) {
	m := newMock(nil)
	ctx := context.Background()

	for _, ds := range []string{"", "HERE", "esri", "GrabMaps", "OpenData", "Bogus"} {
		_, err := m.CreatePlaceIndex(ctx, &driver.CreatePlaceIndexInput{IndexName: "idx", DataSource: ds})
		requireException(t, err, driver.ExValidation)

		_, err = m.CreateRouteCalculator(ctx, &driver.CreateRouteCalculatorInput{CalculatorName: "calc", DataSource: ds})
		requireException(t, err, driver.ExValidation)
	}

	requireEmpty(t, m)

	for _, ds := range []string{"Esri", "Grab", "Here"} {
		idx, err := m.CreatePlaceIndex(ctx, &driver.CreatePlaceIndexInput{IndexName: ds, DataSource: ds})
		requireNoError(t, err)

		calc, err := m.CreateRouteCalculator(ctx, &driver.CreateRouteCalculatorInput{CalculatorName: ds, DataSource: ds})
		requireNoError(t, err)

		if idx.DataSource != ds || calc.DataSource != ds {
			t.Fatalf("DataSource = %q and %q, want %q", idx.DataSource, calc.DataSource, ds)
		}
	}
}

func TestCreateMapValidatesStyle(t *testing.T) {
	m := newMock(nil)
	ctx := context.Background()

	for _, style := range []string{"", "NoSuchStyle", "vectoresristreets", "VectorEsriBogus", "VectorHereBogus"} {
		_, err := m.CreateMap(ctx, &driver.CreateMapInput{
			MapName: "m", Configuration: driver.MapConfiguration{Style: style},
		})
		requireException(t, err, driver.ExValidation)
	}

	requireEmpty(t, m)

	for _, style := range []string{
		"VectorEsriDarkGrayCanvas", "RasterEsriImagery", "VectorEsriLightGrayCanvas", "VectorEsriTopographic",
		"VectorEsriStreets", "VectorEsriNavigation",
		"VectorHereContrast", "VectorHereBerlin", "VectorHereExplore", "VectorHereExploreTruck",
		"RasterHereExploreSatellite", "HybridHereExploreSatellite",
		"VectorGrabStandardLight", "VectorGrabStandardDark",
		"VectorOpenDataStandardLight", "VectorOpenDataStandardDark",
		"VectorOpenDataVisualizationLight", "VectorOpenDataVisualizationDark",
	} {
		_, err := m.CreateMap(ctx, &driver.CreateMapInput{
			MapName: style, Configuration: driver.MapConfiguration{Style: style},
		})
		requireNoError(t, err)
	}
}

func TestTrackerPositionFilteringValues(t *testing.T) {
	m := newMock(nil)
	ctx := context.Background()

	_, err := m.CreateTracker(ctx, &driver.CreateTrackerInput{TrackerName: "bad", PositionFiltering: "Bogus"})
	requireException(t, err, driver.ExValidation)
	requireEmpty(t, m)

	for _, want := range []string{"TimeBased", "DistanceBased", "AccuracyBased"} {
		_, err = m.CreateTracker(ctx, &driver.CreateTrackerInput{TrackerName: want, PositionFiltering: want})
		requireNoError(t, err)

		bogus, desc := "Bogus", "changed"
		_, err = m.UpdateTracker(ctx, &driver.UpdateTrackerInput{
			TrackerName: want, PositionFiltering: &bogus, Description: &desc,
		})
		requireException(t, err, driver.ExValidation)

		got, err := m.DescribeTracker(ctx, want)
		requireNoError(t, err)

		if got.PositionFiltering != want || got.Description != "" {
			t.Fatalf("after refused update: %+v", got)
		}

		_, err = m.UpdateTracker(ctx, &driver.UpdateTrackerInput{TrackerName: want, PositionFiltering: &want})
		requireNoError(t, err)
	}
}

func TestPlaceIndexIntendedUseValues(t *testing.T) {
	m := newMock(nil)
	ctx := context.Background()
	bogus := driver.DataSourceConfiguration{IntendedUse: "Bogus"}

	_, err := m.CreatePlaceIndex(ctx, &driver.CreatePlaceIndexInput{
		IndexName: "idx", DataSource: "Esri", DataSourceConfiguration: bogus,
	})
	requireException(t, err, driver.ExValidation)
	requireEmpty(t, m)

	storage := driver.DataSourceConfiguration{IntendedUse: "Storage"}
	_, err = m.CreatePlaceIndex(ctx, &driver.CreatePlaceIndexInput{
		IndexName: "idx", DataSource: "Esri", DataSourceConfiguration: storage,
	})
	requireNoError(t, err)

	_, err = m.UpdatePlaceIndex(ctx, &driver.UpdatePlaceIndexInput{IndexName: "idx", DataSourceConfiguration: &bogus})
	requireException(t, err, driver.ExValidation)

	got, err := m.DescribePlaceIndex(ctx, "idx")
	requireNoError(t, err)

	if got.DataSourceConfiguration != storage {
		t.Fatalf("after refused update: %+v", got.DataSourceConfiguration)
	}
}

func TestUpdateValidatesPricingPlan(t *testing.T) {
	m := newMock(nil)
	ctx := context.Background()

	for _, create := range creators(m) {
		requireNoError(t, create("res", ""))
	}

	updates := map[string]func(plan *string) error{
		"map": func(plan *string) error {
			_, err := m.UpdateMap(ctx, &driver.UpdateMapInput{MapName: "res", PricingPlan: plan})

			return err
		},
		"place index": func(plan *string) error {
			_, err := m.UpdatePlaceIndex(ctx, &driver.UpdatePlaceIndexInput{IndexName: "res", PricingPlan: plan})

			return err
		},
		"route calculator": func(plan *string) error {
			_, err := m.UpdateRouteCalculator(ctx, &driver.UpdateRouteCalculatorInput{CalculatorName: "res", PricingPlan: plan})

			return err
		},
		"geofence collection": func(plan *string) error {
			_, err := m.UpdateGeofenceCollection(ctx, &driver.UpdateGeofenceCollectionInput{
				CollectionName: "res", PricingPlan: plan,
			})

			return err
		},
		"tracker": func(plan *string) error {
			_, err := m.UpdateTracker(ctx, &driver.UpdateTrackerInput{TrackerName: "res", PricingPlan: plan})

			return err
		},
	}

	bad, good := "MobileAssetTracking", "RequestBasedUsage"

	for kind, update := range updates {
		t.Run(kind, func(t *testing.T) {
			requireException(t, update(&bad), driver.ExValidation)
			requireNoError(t, update(&good))
			requireNoError(t, update(nil))
		})
	}
}

func TestInvalidNameLookup(t *testing.T) {
	m := newMock(nil)
	ctx := context.Background()

	_, err := m.DescribeMap(ctx, "has space")
	requireException(t, err, driver.ExValidation)

	_, err = m.UpdateMap(ctx, &driver.UpdateMapInput{MapName: "has space"})
	requireException(t, err, driver.ExValidation)
	requireException(t, m.DeleteMap(ctx, "has space"), driver.ExValidation)
	requireException(t, m.DeleteMap(ctx, "ghost"), driver.ExResourceNotFound)
}

// State saved before the validation existed can hold any of the refused values.
func TestRestoredInvalidValuesStayUsable(t *testing.T) {
	m := newMock(nil)
	ctx := context.Background()

	requireNoError(t, m.Restore(ctx, snapshot.Segment{State: json.RawMessage(`{
		"maps": {"old map": {"Name": "old map", "Arn": "arn:aws:geo:us-east-1:000000000000:map/old map",
			"Configuration": {"Style": "NoSuchStyle"}, "DataSource": "Esri", "PricingPlan": "Bogus"}},
		"trackers": {"old trk": {"Name": "old trk", "PositionFiltering": "Bogus",
			"PricingPlan": "MobileAssetTracking", "PricingPlanDataSource": "Esri"}}
	}`)}))

	got, err := m.DescribeMap(ctx, "old map")
	requireNoError(t, err)

	if got.Configuration.Style != "NoSuchStyle" || got.PricingPlan != "RequestBasedUsage" {
		t.Fatalf("restored map = %+v", got)
	}

	desc := "still here"
	_, err = m.UpdateMap(ctx, &driver.UpdateMapInput{MapName: "old map", Description: &desc})
	requireNoError(t, err)
	requireNoError(t, m.TagResource(ctx, got.Arn, map[string]string{"a": "b"}))
	requireNoError(t, m.DeleteMap(ctx, "old map"))

	trk, _, err := m.ListTrackers(ctx, driver.Page{})
	requireNoError(t, err)

	if len(trk) != 1 || trk[0].PricingPlan != "RequestBasedUsage" || trk[0].PricingPlanDataSource != "" {
		t.Fatalf("restored trackers = %+v", trk)
	}

	requireNoError(t, m.DeleteTracker(ctx, "old trk"))
}
