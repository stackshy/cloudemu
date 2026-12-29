package networkconnectivity_test

import (
	"encoding/json"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/providers/gcp/networkconnectivity"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	nccdriver "github.com/stackshy/cloudemu/v2/services/networkconnectivity/driver"
)

func TestRefusals(t *testing.T) {
	m := networkconnectivity.New(config.NewOptions(), operations.New(config.RealClock{}, operations.Limits{}))

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{
			Name: "hub", Reason: "invalidArgument",
			Message: "hubId is required",
			Call: func() error {
				_, _, err := m.CreateHub(t.Context(), &nccdriver.Config{Project: "demo", Location: "us-central1"})

				return err
			},
		},
		{
			Name: "spoke", Reason: "invalidArgument",
			Message: "spokeId is required",
			Call: func() error {
				_, _, err := m.CreateSpoke(t.Context(), &nccdriver.Config{Project: "demo", Location: "us-central1"})

				return err
			},
		},
		{
			Name: "spoke without a link",
			Message: "a spoke must set exactly one of linkedVpcNetwork, linkedVpnTunnels, linkedInterconnectAttachments, " +
				"linkedRouterApplianceInstances",
			Call: func() error {
				_, _, err := m.CreateSpoke(t.Context(), &nccdriver.Config{Project: "demo", Location: "us-central1", ID: "x"})

				return err
			},
		},
		{
			Name: "spoke with two links",
			Message: "a spoke must set exactly one of linkedVpcNetwork, linkedVpnTunnels, linkedInterconnectAttachments, " +
				"linkedRouterApplianceInstances",
			Call: func() error {
				_, _, err := m.CreateSpoke(t.Context(), &nccdriver.Config{
					Project: "demo", Location: "us-central1", ID: "x",
					Fields: map[string]json.RawMessage{"linkedVpcNetwork": json.RawMessage(`{}`), "linkedVpnTunnels": json.RawMessage(`{}`)},
				})

				return err
			},
		},
	})
}
