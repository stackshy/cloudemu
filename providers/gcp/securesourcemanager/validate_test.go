package securesourcemanager_test

import (
	"encoding/json"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/providers/gcp/securesourcemanager"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	ssmdriver "github.com/stackshy/cloudemu/v2/services/securesourcemanager/driver"
)

func TestRefusals(t *testing.T) {
	m := securesourcemanager.New(config.NewOptions(), operations.New(config.RealClock{}, operations.Limits{}))

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{
			Name: "instance", Reason: "invalidArgument",
			Message: "instanceId is required",
			Call: func() error {
				_, _, err := m.CreateInstance(t.Context(), &ssmdriver.Config{Project: "demo", Location: "us-central1"})

				return err
			},
		},
		{
			Name: "repository", Reason: "invalidArgument",
			Message: "repositoryId is required",
			Call: func() error {
				_, _, err := m.CreateRepository(t.Context(), &ssmdriver.Config{Project: "demo", Location: "us-central1"})

				return err
			},
		},
		{
			Name: "branchRule", Reason: "invalidArgument",
			Message: "branchRuleId is required",
			Call: func() error {
				_, _, err := m.CreateBranchRule(t.Context(), &ssmdriver.Config{Project: "demo", Location: "us-central1", Repository: "none"})

				return err
			},
		},
		{
			Name: "repository without an instance", Reason: "invalidArgument",
			Message: "repository must set the instance it is hosted in",
			Call: func() error {
				_, _, err := m.CreateRepository(t.Context(), &ssmdriver.Config{
					Project: "demo", Location: "us-central1", ID: "x",
					Fields: map[string]json.RawMessage{"instance": json.RawMessage(`null`)},
				})

				return err
			},
		},
	})
}
