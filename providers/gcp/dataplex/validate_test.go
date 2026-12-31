package dataplex_test

import (
	"encoding/json"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/providers/gcp/dataplex"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	dpdriver "github.com/stackshy/cloudemu/v2/services/dataplex/driver"
)

func TestRefusals(t *testing.T) {
	m := dataplex.New(config.NewOptions(), operations.New(config.RealClock{}, operations.Limits{}))

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{
			Name: "lake", Reason: "invalidArgument",
			Message: "lakeId is required",
			Call: func() error {
				_, _, err := m.CreateLake(t.Context(), &dpdriver.Config{Project: "demo", Location: "us-central1"})

				return err
			},
		},
		{
			Name: "zone", Reason: "invalidArgument",
			Message: "zoneId is required",
			Call: func() error {
				_, _, err := m.CreateZone(t.Context(), &dpdriver.Config{Project: "demo", Location: "us-central1", Lake: "none"})

				return err
			},
		},
		{
			Name: "asset", Reason: "invalidArgument",
			Message: "assetId is required",
			Call: func() error {
				_, _, err := m.CreateAsset(t.Context(), &dpdriver.Config{Project: "demo", Location: "us-central1", Lake: "none", Zone: "none"})

				return err
			},
		},
		{
			Name: "zone type", Reason: "invalidArgument",
			Message: "zone type is required and must be one of RAW, CURATED",
			Call: func() error {
				_, _, err := m.CreateZone(t.Context(), &dpdriver.Config{
					Project: "demo", Location: "us-central1", ID: "x",
					Fields: map[string]json.RawMessage{"type": json.RawMessage(`"BAD"`)},
				})

				return err
			},
		},
		{
			Name: "zone location type", Reason: "invalidArgument",
			Message: "zone resourceSpec.locationType is required and must be one of SINGLE_REGION, MULTI_REGION",
			Call: func() error {
				_, _, err := m.CreateZone(t.Context(), &dpdriver.Config{
					Project: "demo", Location: "us-central1", ID: "x",
					Fields: map[string]json.RawMessage{"type": json.RawMessage(`"RAW"`), "resourceSpec": json.RawMessage(`{"locationType":"BAD"}`)},
				})

				return err
			},
		},
		{
			Name: "asset type", Reason: "invalidArgument",
			Message: "asset resourceSpec.type is required and must be one of STORAGE_BUCKET, BIGQUERY_DATASET",
			Call: func() error {
				_, _, err := m.CreateAsset(t.Context(), &dpdriver.Config{
					Project: "demo", Location: "us-central1", ID: "x",
					Fields: map[string]json.RawMessage{"resourceSpec": json.RawMessage(`{"type":"BAD"}`)},
				})

				return err
			},
		},
		{
			Name: "zone type in a patch", Reason: "invalidArgument",
			Message: "zone type is required and must be one of RAW, CURATED",
			Call: func() error {
				_, _, err := m.PatchZone(t.Context(), &dpdriver.Config{
					Project: "demo", Location: "us-central1", ID: "x",
					Fields: map[string]json.RawMessage{"type": json.RawMessage(`"BAD"`)},
				}, nil)

				return err
			},
		},
		{
			Name: "asset type in a patch", Reason: "invalidArgument",
			Message: "asset resourceSpec.type is required and must be one of STORAGE_BUCKET, BIGQUERY_DATASET",
			Call: func() error {
				_, _, err := m.PatchAsset(t.Context(), &dpdriver.Config{
					Project: "demo", Location: "us-central1", ID: "x",
					Fields: map[string]json.RawMessage{"resourceSpec": json.RawMessage(`{"type":"BAD"}`)},
				}, nil)

				return err
			},
		},
	})
}
