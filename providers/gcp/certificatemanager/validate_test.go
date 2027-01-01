package certificatemanager_test

import (
	"encoding/json"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/providers/gcp/certificatemanager"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	cmdriver "github.com/stackshy/cloudemu/v2/services/certificatemanager/driver"
)

func TestRefusals(t *testing.T) {
	m := certificatemanager.New(config.NewOptions(), operations.New(config.RealClock{}, operations.Limits{}))

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{
			Name: "certificate", Reason: "invalidArgument",
			Message: "certificateId is required",
			Call: func() error {
				_, _, err := m.CreateCertificate(t.Context(), &cmdriver.Config{Project: "demo", Location: "us-central1"})

				return err
			},
		},
		{
			Name: "certificateMap", Reason: "invalidArgument",
			Message: "certificateMapId is required",
			Call: func() error {
				_, _, err := m.CreateCertificateMap(t.Context(), &cmdriver.Config{Project: "demo", Location: "us-central1"})

				return err
			},
		},
		{
			Name: "certificateMapEntry", Reason: "invalidArgument",
			Message: "certificateMapEntryId is required",
			Call: func() error {
				_, _, err := m.CreateCertificateMapEntry(t.Context(), &cmdriver.Config{Project: "demo", Location: "us-central1", Parent: "none"})

				return err
			},
		},
		{
			Name: "dnsAuthorization", Reason: "invalidArgument",
			Message: "dnsAuthorizationId is required",
			Call: func() error {
				_, _, err := m.CreateDNSAuthorization(t.Context(), &cmdriver.Config{Project: "demo", Location: "us-central1"})

				return err
			},
		},
		{
			Name: "certificate of no type", Reason: "invalidArgument",
			Message: "certificate must set one of managed or self_managed",
			Call: func() error {
				_, _, err := m.CreateCertificate(t.Context(), &cmdriver.Config{
					Project: "demo", Location: "us-central1", ID: "x",
					Fields: map[string]json.RawMessage{"managed": json.RawMessage(`null`)},
				})

				return err
			},
		},
		{
			Name: "certificate of both types", Reason: "invalidArgument",
			Message: "certificate must set exactly one of managed or self_managed, not both",
			Call: func() error {
				_, _, err := m.CreateCertificate(t.Context(), &cmdriver.Config{
					Project: "demo", Location: "us-central1", ID: "x",
					Fields: map[string]json.RawMessage{"managed": json.RawMessage(`{}`), "selfManaged": json.RawMessage(`{}`)},
				})

				return err
			},
		},
	})
}
