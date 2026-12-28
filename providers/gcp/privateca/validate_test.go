package privateca_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/providers/gcp/privateca"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	pcadriver "github.com/stackshy/cloudemu/v2/services/privateca/driver"
)

func TestRefusals(t *testing.T) {
	m := privateca.New(config.NewOptions(), operations.New(config.RealClock{}, operations.Limits{}))

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{
			Name: "caPool", Reason: "invalidArgument",
			Message: "caPoolId is required",
			Call: func() error {
				_, _, err := m.CreateCaPool(t.Context(), &pcadriver.Config{Project: "demo", Location: "us-central1"})

				return err
			},
		},
		{
			Name: "certificateAuthority", Reason: "invalidArgument",
			Message: "certificateAuthorityId is required",
			Call: func() error {
				_, _, err := m.CreateCertificateAuthority(t.Context(), &pcadriver.Config{Project: "demo", Location: "us-central1", CaPool: "none"})

				return err
			},
		},
		{
			Name: "certificateTemplate", Reason: "invalidArgument",
			Message: "certificateTemplateId is required",
			Call: func() error {
				_, _, err := m.CreateCertificateTemplate(t.Context(), &pcadriver.Config{Project: "demo", Location: "us-central1"})

				return err
			},
		},
		{
			Name: "certificate", Reason: "invalidArgument",
			Message: "certificateId is required",
			Call: func() error {
				_, err := m.CreateCertificate(t.Context(), &pcadriver.Config{Project: "demo", Location: "us-central1", CaPool: "none"})

				return err
			},
		},
	})
}
