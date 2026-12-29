package clouddeploy_test

import (
	"encoding/json"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/providers/gcp/clouddeploy"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	cdriver "github.com/stackshy/cloudemu/v2/services/clouddeploy/driver"
)

func TestRefusals(t *testing.T) {
	m := clouddeploy.New(config.NewOptions(), operations.New(config.RealClock{}, operations.Limits{}))

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{
			Name: "deliveryPipeline", Reason: "invalidArgument",
			Message: "deliveryPipelineId is required",
			Call: func() error {
				_, _, err := m.CreatePipeline(t.Context(), &cdriver.Config{Project: "demo", Location: "us-central1"})

				return err
			},
		},
		{
			Name: "target", Reason: "invalidArgument",
			Message: "targetId is required",
			Call: func() error {
				_, _, err := m.CreateTarget(t.Context(), &cdriver.Config{Project: "demo", Location: "us-central1"})

				return err
			},
		},
		{
			Name: "target without a runtime", Reason: "invalidArgument",
			Message: "exactly one of gke, anthosCluster, run, multiTarget, customTarget must be set",
			Call: func() error {
				_, _, err := m.CreateTarget(t.Context(), &cdriver.Config{Project: "demo", Location: "us-central1", ID: "x"})

				return err
			},
		},
		{
			Name: "target with two runtimes", Reason: "invalidArgument",
			Message: "exactly one of gke, anthosCluster, run, multiTarget, customTarget must be set",
			Call: func() error {
				_, _, err := m.CreateTarget(t.Context(), &cdriver.Config{
					Project: "demo", Location: "us-central1", ID: "x",
					Fields: map[string]json.RawMessage{"gke": json.RawMessage(`{}`), "run": json.RawMessage(`{}`)},
				})

				return err
			},
		},
	})
}
