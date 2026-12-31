package binaryauthorization_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/providers/gcp/binaryauthorization"
	"github.com/stackshy/cloudemu/v2/services/binaryauthorization/driver"
)

func TestRefusals(t *testing.T) {
	m := binaryauthorization.New(config.NewOptions())

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{
			Name: "attestor", Reason: "invalidArgument",
			Message: "attestorId is required",
			Call: func() error {
				_, err := m.CreateAttestor(t.Context(), "demo", "", driver.AttestorConfig{})

				return err
			},
		},
	})
}
