package datafusion_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/providers/gcp/datafusion"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	dfdriver "github.com/stackshy/cloudemu/v2/services/datafusion/driver"
)

func TestRefusals(t *testing.T) {
	m := datafusion.New(config.NewOptions(), operations.New(config.RealClock{}, operations.Limits{}))

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{
			Name: "instance", Reason: "invalidArgument",
			Message: "instanceId is required",
			Call: func() error {
				_, _, err := m.CreateInstance(t.Context(), &dfdriver.Config{Project: "demo", Location: "us-central1"})

				return err
			},
		},
	})
}
