package apigateway_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/providers/gcp/apigateway"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	agdriver "github.com/stackshy/cloudemu/v2/services/apigatewaygcp/driver"
)

func TestRefusals(t *testing.T) {
	m := apigateway.New(config.NewOptions(), operations.New(config.RealClock{}, operations.Limits{}))

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{
			Name: "api", Reason: "invalidArgument",
			Message: "apiId is required",
			Call: func() error {
				_, _, err := m.CreateAPI(t.Context(), &agdriver.Config{Project: "demo", Location: "us-central1"})

				return err
			},
		},
		{
			Name: "apiConfig", Reason: "invalidArgument",
			Message: "apiConfigId is required",
			Call: func() error {
				_, _, err := m.CreateAPIConfig(t.Context(), &agdriver.Config{Project: "demo", Location: "us-central1", API: "none"})

				return err
			},
		},
		{
			Name: "gateway", Reason: "invalidArgument",
			Message: "gatewayId is required",
			Call: func() error {
				_, _, err := m.CreateGateway(t.Context(), &agdriver.Config{Project: "demo", Location: "us-central1"})

				return err
			},
		},
	})
}
