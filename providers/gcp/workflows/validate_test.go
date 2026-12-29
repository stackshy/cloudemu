package workflows_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/providers/gcp/workflows"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	wdriver "github.com/stackshy/cloudemu/v2/services/workflows/driver"
)

func TestRefusals(t *testing.T) {
	m := workflows.New(config.NewOptions(), operations.New(config.RealClock{}, operations.Limits{}))

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{
			Name: "workflow", Reason: "invalidArgument",
			Message: "workflowId is required",
			Call: func() error {
				_, _, err := m.CreateWorkflow(t.Context(), &wdriver.Config{Project: "demo", Location: "us-central1"})

				return err
			},
		},
	})
}
