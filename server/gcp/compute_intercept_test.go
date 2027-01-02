package gcp_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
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

// TestComputeEngineKeepsOperationNames: the reads and settings that moved their
// checks into the provider still fail under the operation names they had.
func TestComputeEngineKeepsOperationNames(t *testing.T) {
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

	if _, err = svc.Instances.Insert(project, zone, &compute.Instance{
		Name: "vm", MachineType: "zones/" + zone + "/machineTypes/e2-small",
		Disks: []*compute.AttachedDisk{{Boot: true, InitializeParams: &compute.AttachedDiskInitializeParams{
			SourceImage: "projects/debian-cloud/global/images/family/debian-12",
		}}},
		NetworkInterfaces: []*compute.NetworkInterface{{
			Network:       "global/networks/default",
			AccessConfigs: []*compute.AccessConfig{{Name: "External NAT"}},
		}},
	}).Context(t.Context()).Do(); err != nil {
		t.Fatal(err)
	}

	if _, err = svc.InstanceGroups.Insert(project, zone, &compute.InstanceGroup{Name: "ig"}).Context(t.Context()).Do(); err != nil {
		t.Fatal(err)
	}

	if _, err = svc.BackendServices.Insert(project, &compute.BackendService{Name: "bs"}).Context(t.Context()).Do(); err != nil {
		t.Fatal(err)
	}

	if _, err = svc.Images.Insert(project, &compute.Image{
		Name: "img", SourceDisk: "zones/" + zone + "/disks/vm",
	}).Context(t.Context()).Do(); err != nil {
		t.Fatal(err)
	}

	ops := []struct {
		service, operation string
		call               func(ctx context.Context) error
	}{
		{"compute", "DescribeVolumes", func(ctx context.Context) error {
			_, err := svc.Disks.List(project, zone).Context(ctx).Do()
			return err
		}},
		{"compute", "DescribeInstances", func(ctx context.Context) error {
			_, err := svc.Instances.List(project, zone).Context(ctx).Do()
			return err
		}},
		{"compute", "GetConsoleOutput", func(ctx context.Context) error {
			_, err := svc.Instances.GetSerialPortOutput(project, zone, "vm").Context(ctx).Do()
			return err
		}},
		{"compute", "GetMachineTypeGCP", func(ctx context.Context) error {
			_, err := svc.MachineTypes.Get(project, zone, "e2-small").Context(ctx).Do()
			return err
		}},
		{"compute", "MutateInstanceGCP", func(ctx context.Context) error {
			_, err := svc.Instances.SetDeletionProtection(project, zone, "vm").DeletionProtection(false).Context(ctx).Do()
			return err
		}},
		{"compute", "MutateInstanceGCP", func(ctx context.Context) error {
			_, err := svc.Instances.SetLabels(project, zone, "vm",
				&compute.InstancesSetLabelsRequest{Labels: map[string]string{"a": "b"}}).Context(ctx).Do()
			return err
		}},
		{"compute", "SetImageLabelsGCP", func(ctx context.Context) error {
			_, err := svc.Images.SetLabels(project, "img",
				&compute.GlobalSetLabelsRequest{Labels: map[string]string{"a": "b"}}).Context(ctx).Do()
			return err
		}},
		{"compute", "SetImageLabelsGCP", func(ctx context.Context) error {
			_, err := svc.Images.Patch(project, "img", &compute.Image{Family: "f"}).Context(ctx).Do()
			return err
		}},
		{"loadbalancer", "GetGCPResource", func(ctx context.Context) error {
			_, err := svc.BackendServices.GetHealth(project, "bs", &compute.ResourceGroupReference{
				Group: "zones/" + zone + "/instanceGroups/ig",
			}).Context(ctx).Do()

			return err
		}},
	}

	for _, op := range ops {
		rule := engine.Apply(chaos.ProbabilisticFailure(op.service, op.operation, errors.New("boom"), 1, time.Hour))
		if err := op.call(t.Context()); err == nil {
			t.Errorf("%s succeeded under a certain fault", op.operation)
		}

		rule.Stop()

		if err := op.call(t.Context()); err != nil {
			t.Errorf("%s without a fault: %v", op.operation, err)
		}
	}

	// These checks belong to the operation. Separate driver calls would
	// trigger the faults before the lookup or deletion reaches Compute.
	for _, check := range []string{"GetZoneGCP", "CheckNetworkInterfaceGCP", "FindInstanceGCP"} {
		engine.Apply(chaos.ProbabilisticFailure("compute", check, errors.New("separate lookup"), 1, time.Hour))
	}

	machine, err := svc.MachineTypes.Get(project, zone, "e2-small").Context(t.Context()).Do()
	if err != nil || machine.Name != "e2-small" {
		t.Fatalf("machineTypes.get returned %v, %v", machine, err)
	}

	fault := engine.Apply(chaos.ProbabilisticFailure("compute", "DeleteAccessConfigGCP", errors.New("boom"), 1, time.Hour))

	if _, err := svc.Instances.DeleteAccessConfig(project, zone, "vm", "External NAT", "nic0").Context(t.Context()).Do(); err == nil {
		t.Error("DeleteAccessConfigGCP succeeded under a certain fault")
	} else if !strings.Contains(err.Error(), "boom") {
		t.Errorf("deleteAccessConfig: %v, want the injected fault", err)
	}

	fault.Stop()

	op, err := svc.Instances.DeleteAccessConfig(project, zone, "vm", "External NAT", "nic0").Context(t.Context()).Do()
	if err != nil {
		t.Fatal(err)
	}

	if op.TargetId == 0 || !strings.HasSuffix(op.TargetLink, "/zones/"+zone+"/instances/vm") {
		t.Errorf("deleteAccessConfig target = %q (%d), want vm and its ID", op.TargetLink, op.TargetId)
	}
}
