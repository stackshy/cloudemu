package gkebackup_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/providers/gcp/gkebackup"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	gkbdriver "github.com/stackshy/cloudemu/v2/services/gkebackup/driver"
)

func TestRefusals(t *testing.T) {
	m := gkebackup.New(config.NewOptions(), operations.New(config.RealClock{}, operations.Limits{}))

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{
			Name: "backupPlan", Reason: "invalidArgument",
			Message: "backupPlanId is required",
			Call: func() error {
				_, _, err := m.CreateBackupPlan(t.Context(), &gkbdriver.Config{Project: "demo", Location: "us-central1"})

				return err
			},
		},
		{
			Name: "restorePlan", Reason: "invalidArgument",
			Message: "restorePlanId is required",
			Call: func() error {
				_, _, err := m.CreateRestorePlan(t.Context(), &gkbdriver.Config{Project: "demo", Location: "us-central1"})

				return err
			},
		},
	})
}
