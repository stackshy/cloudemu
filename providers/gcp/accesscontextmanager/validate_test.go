package accesscontextmanager_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/providers/gcp/accesscontextmanager"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	acmdriver "github.com/stackshy/cloudemu/v2/services/accesscontextmanager/driver"
)

func TestRefusals(t *testing.T) {
	m := accesscontextmanager.New(config.NewOptions(), operations.New(config.RealClock{}, operations.Limits{}))

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{
			Name: "accessLevel", Reason: "invalidArgument",
			Message: "accessLevelId is required",
			Call: func() error {
				_, _, err := m.CreateAccessLevel(t.Context(), &acmdriver.ChildConfig{PolicyNumber: "1"})

				return err
			},
		},
		{
			Name: "servicePerimeter", Reason: "invalidArgument",
			Message: "servicePerimeterId is required",
			Call: func() error {
				_, _, err := m.CreateServicePerimeter(t.Context(), &acmdriver.ChildConfig{PolicyNumber: "1"})

				return err
			},
		},
	})
}
