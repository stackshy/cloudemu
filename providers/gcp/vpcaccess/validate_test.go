package vpcaccess_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/providers/gcp/vpcaccess"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	vpcdriver "github.com/stackshy/cloudemu/v2/services/vpcaccess/driver"
)

func TestRefusals(t *testing.T) {
	m := vpcaccess.New(config.NewOptions(), operations.New(config.RealClock{}, operations.Limits{}))

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{
			Name: "connector", Reason: "invalidArgument",
			Message: "connectorId is required",
			Call: func() error {
				_, _, err := m.CreateConnector(t.Context(), &vpcdriver.Config{Project: "demo", Location: "us-central1"})

				return err
			},
		},
	})
}
