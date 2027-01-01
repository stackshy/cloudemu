package gcp_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	compute "google.golang.org/api/compute/v1"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/chaos"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestComputeEngineObservesChaos: a chaos rule on the instance templates, the
// managed instance groups and the project settings reaches a Compute Engine SDK
// client that writes and reads them.
func TestComputeEngineObservesChaos(t *testing.T) {
	const (
		project = "mock-project"
		zone    = "us-central1-a"
	)

	engine := chaos.New(config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)))
	t.Cleanup(engine.Stop)

	cloud := cloudemu.NewGCP(config.WithProjectID(project), config.WithInterceptors(engine))
	ts := httptest.NewServer(gcpserver.New(gcpserver.DriversFrom(cloud)))
	t.Cleanup(ts.Close)

	svc, err := compute.NewService(t.Context(), sdkconfig.GCP(ts.URL, ts.Client(), "")...)
	if err != nil {
		t.Fatal(err)
	}

	svc.BasePath = ts.URL + "/compute/v1/"

	ops := []struct {
		operation string
		call      func(ctx context.Context) error
	}{
		{"CreateInstanceTemplateGCP", func(ctx context.Context) error {
			_, err := svc.InstanceTemplates.Insert(project, &compute.InstanceTemplate{
				Name: "it", Properties: &compute.InstanceProperties{MachineType: "e2-small"},
			}).Context(ctx).Do()

			return err
		}},
		{"GetInstanceTemplateGCP", func(ctx context.Context) error {
			_, err := svc.InstanceTemplates.Get(project, "it").Context(ctx).Do()
			return err
		}},
		{"CreateInstanceGroupManagerGCP", func(ctx context.Context) error {
			_, err := svc.InstanceGroupManagers.Insert(project, zone, &compute.InstanceGroupManager{
				Name: "mig", TargetSize: 1, InstanceTemplate: "global/instanceTemplates/it",
			}).Context(ctx).Do()

			return err
		}},
		{"GetInstanceGroupManagerGCP", func(ctx context.Context) error {
			_, err := svc.InstanceGroupManagers.Get(project, zone, "mig").Context(ctx).Do()
			return err
		}},
		{"SetDefaultNetworkTierGCP", func(ctx context.Context) error {
			_, err := svc.Projects.SetDefaultNetworkTier(project,
				&compute.ProjectsSetDefaultNetworkTierRequest{NetworkTier: "STANDARD"}).Context(ctx).Do()

			return err
		}},
		{"GetProjectSettingsGCP", func(ctx context.Context) error {
			_, err := svc.Projects.Get(project).Context(ctx).Do()
			return err
		}},
	}

	for _, op := range ops {
		rule := engine.Apply(chaos.ProbabilisticFailure("compute", op.operation, errors.New("boom"), 1, time.Hour))
		if err := op.call(t.Context()); err == nil {
			t.Errorf("%s succeeded under a certain fault", op.operation)
		}

		rule.Stop()

		if err := op.call(t.Context()); err != nil {
			t.Errorf("%s without a fault: %v", op.operation, err)
		}
	}
}
