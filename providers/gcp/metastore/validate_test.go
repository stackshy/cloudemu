package metastore_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/providers/gcp/metastore"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	msdriver "github.com/stackshy/cloudemu/v2/services/metastore/driver"
)

func TestRefusals(t *testing.T) {
	m := metastore.New(config.NewOptions(), operations.New(config.RealClock{}, operations.Limits{}))

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{
			Name: "service", Reason: "invalidArgument",
			Message: "serviceId is required",
			Call: func() error {
				_, _, err := m.CreateService(t.Context(), &msdriver.Config{Project: "demo", Location: "us-central1"})

				return err
			},
		},
	})
}
