package gkehub_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/providers/gcp/gkehub"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	gdriver "github.com/stackshy/cloudemu/v2/services/gkehub/driver"
)

func TestRefusals(t *testing.T) {
	m := gkehub.New(config.NewOptions(), operations.New(config.RealClock{}, operations.Limits{}))

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{
			Name: "membership", Reason: "invalidArgument",
			Message: "membershipId is required",
			Call: func() error {
				_, _, err := m.CreateMembership(t.Context(), &gdriver.Config{Project: "demo", Location: "us-central1"})

				return err
			},
		},
		{
			Name: "feature", Reason: "invalidArgument",
			Message: "featureId is required",
			Call: func() error {
				_, _, err := m.CreateFeature(t.Context(), &gdriver.Config{Project: "demo", Location: "us-central1"})

				return err
			},
		},
	})
}
