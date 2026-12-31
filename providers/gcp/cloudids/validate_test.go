package cloudids_test

import (
	"encoding/json"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/providers/gcp/cloudids"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	idsdriver "github.com/stackshy/cloudemu/v2/services/cloudids/driver"
)

func TestRefusals(t *testing.T) {
	m := cloudids.New(config.NewOptions(), operations.New(config.RealClock{}, operations.Limits{}))

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{
			Name: "endpoint", Reason: "invalidArgument",
			Message: "endpointId is required",
			Call: func() error {
				_, _, err := m.CreateEndpoint(t.Context(), &idsdriver.Config{Project: "demo", Location: "us-central1"})

				return err
			},
		},
		{
			Name: "no severity", Reason: "invalidArgument",
			Message: "severity is required",
			Call: func() error {
				_, _, err := m.CreateEndpoint(t.Context(), &idsdriver.Config{Project: "demo", Location: "us-central1", ID: "x"})

				return err
			},
		},
		{
			Name: "unspecified severity", Reason: "invalidArgument",
			Message: "severity is required",
			Call: func() error {
				_, _, err := m.CreateEndpoint(t.Context(), &idsdriver.Config{
					Project: "demo", Location: "us-central1", ID: "x",
					Fields: map[string]json.RawMessage{"severity": json.RawMessage(`"SEVERITY_UNSPECIFIED"`)},
				})

				return err
			},
		},
		{
			Name: "severity is no string", Reason: "invalidArgument",
			Message: "severity must be a string enum value",
			Call: func() error {
				_, _, err := m.CreateEndpoint(t.Context(), &idsdriver.Config{
					Project: "demo", Location: "us-central1", ID: "x",
					Fields: map[string]json.RawMessage{"severity": json.RawMessage(`{}`)},
				})

				return err
			},
		},
		{
			Name: "unknown severity", Reason: "invalidArgument",
			Message: "severity must be one of INFORMATIONAL, LOW, MEDIUM, HIGH, CRITICAL",
			Call: func() error {
				_, _, err := m.CreateEndpoint(t.Context(), &idsdriver.Config{
					Project: "demo", Location: "us-central1", ID: "x",
					Fields: map[string]json.RawMessage{"severity": json.RawMessage(`"BAD"`)},
				})

				return err
			},
		},
	})
}
