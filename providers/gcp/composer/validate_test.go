package composer_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/providers/gcp/composer"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	cdriver "github.com/stackshy/cloudemu/v2/services/composer/driver"
)

func TestRefusals(t *testing.T) {
	m := composer.New(config.NewOptions(), operations.New(config.RealClock{}, operations.Limits{}))

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{
			Name:    "environment",
			Message: "environment.name is required and must end in the environment id",
			Call: func() error {
				_, _, err := m.CreateEnvironment(t.Context(), &cdriver.CreateEnvironmentConfig{Project: "demo", Location: "us-central1"})

				return err
			},
		},
	})
}
