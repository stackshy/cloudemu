package dataproc_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/providers/gcp/dataproc"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	dpdriver "github.com/stackshy/cloudemu/v2/services/dataproc/driver"
)

func TestRefusals(t *testing.T) {
	m := dataproc.New(config.NewOptions(), operations.New(config.RealClock{}, operations.Limits{}))

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{
			Name:    "cluster",
			Message: "clusterName is required",
			Call: func() error {
				_, _, err := m.CreateCluster(t.Context(), &dpdriver.CreateClusterConfig{ProjectID: "demo", Region: "us-central1"})

				return err
			},
		},
	})
}
