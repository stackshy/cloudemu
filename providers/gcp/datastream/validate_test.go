package datastream_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/providers/gcp/datastream"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	dsdriver "github.com/stackshy/cloudemu/v2/services/datastream/driver"
)

func TestRefusals(t *testing.T) {
	m := datastream.New(config.NewOptions(), operations.New(config.RealClock{}, operations.Limits{}))

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{
			Name: "connectionProfile", Reason: "invalidArgument",
			Message: "connectionProfileId is required",
			Call: func() error {
				_, _, err := m.CreateConnectionProfile(t.Context(), &dsdriver.Config{Project: "demo", Location: "us-central1"})

				return err
			},
		},
		{
			Name: "stream", Reason: "invalidArgument",
			Message: "streamId is required",
			Call: func() error {
				_, _, err := m.CreateStream(t.Context(), &dsdriver.Config{Project: "demo", Location: "us-central1"})

				return err
			},
		},
	})
}
