package compute_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/seedctx"
	"github.com/stackshy/cloudemu/v2/providers/gcp/compute"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func TestScaleOutWithNameLabel(t *testing.T) {
	provider := compute.New(config.NewOptions())
	ctx := t.Context()
	cfg := driver.AutoScalingGroupConfig{
		Name: "group", MinSize: 1, MaxSize: 4, DesiredCapacity: 1,
		InstanceConfig: driver.InstanceConfig{ImageID: "test", Tags: map[string]string{"Name": "workers"}},
		Tags:           map[string]string{"Name": "workers"},
	}
	if _, err := provider.CreateAutoScalingGroup(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	for _, size := range []int{2, 3, 1, 4} {
		if err := provider.SetDesiredCapacity(ctx, cfg.Name, size); err != nil {
			t.Fatalf("scale to %d: %v", size, err)
		}
		group, err := provider.GetAutoScalingGroup(ctx, cfg.Name)
		if err != nil {
			t.Fatal(err)
		}
		if group.CurrentSize != size || group.DesiredCapacity != size || len(group.InstanceIDs) != size {
			t.Fatalf("unexpected capacity: %+v", group)
		}
		vms, err := provider.DescribeInstances(ctx, group.InstanceIDs, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, vm := range vms {
			if vm.State != driver.StateRunning || vm.Tags["Name"] != "workers" || vm.Tags[driver.GCPNameTag] != "" {
				t.Fatalf("unexpected group member: %+v", vm)
			}
		}
	}
}

func TestRepeatedNameLabels(t *testing.T) {
	provider := compute.New(config.NewOptions())
	ctx := t.Context()
	cfg := driver.InstanceConfig{ImageID: "test", Tags: map[string]string{"Name": "workers"}}
	for range 2 {
		vms, err := provider.RunInstances(ctx, cfg, 2)
		if err != nil {
			t.Fatal(err)
		}
		for _, vm := range vms {
			if vm.Tags[driver.GCPNameTag] != "" || vm.Tags["Name"] != "workers" {
				t.Fatalf("portable label changed: %v", vm.Tags)
			}
		}
	}
}

func TestRepeatedSpotNameLabels(t *testing.T) {
	provider := compute.New(config.NewOptions())
	ctx := t.Context()
	cfg := driver.SpotRequestConfig{
		InstanceConfig: driver.InstanceConfig{ImageID: "test", Tags: map[string]string{"Name": "workers"}},
		Count:          2, MaxPrice: 1,
	}
	for range 2 {
		requests, err := provider.RequestSpotInstances(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		if len(requests) != 2 {
			t.Fatalf("got %d spot requests, want 2", len(requests))
		}
		for _, request := range requests {
			vms, err := provider.DescribeInstances(ctx, []string{request.InstanceID}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(vms) != 1 || vms[0].Tags["Name"] != "workers" || vms[0].Tags[driver.GCPNameTag] != "" {
				t.Fatalf("unexpected spot instance: %+v", vms)
			}
		}
	}
}

type blockingLaunchEngine struct {
	entered chan struct{}
	release chan struct{}
}

func (e *blockingLaunchEngine) Provision(ctx context.Context, req config.ComputeProvisionRequest) (config.ComputeProvisionResult, error) {
	if req.ImageID == "blocked" {
		close(e.entered)
		select {
		case <-e.release:
			return config.ComputeProvisionResult{}, errors.New("test provision failure")
		case <-ctx.Done():
			return config.ComputeProvisionResult{}, ctx.Err()
		}
	}
	return config.ComputeProvisionResult{}, nil
}

func (*blockingLaunchEngine) Deprovision(context.Context, string) error { return nil }

func (*blockingLaunchEngine) ConsoleOutput(context.Context, string) ([]byte, error) { return nil, nil }

func TestLaunchReservationDoesNotBlockOtherNames(t *testing.T) {
	ctx := t.Context()
	engine := &blockingLaunchEngine{entered: make(chan struct{}), release: make(chan struct{})}
	defer close(engine.release)
	provider := compute.New(config.NewOptions(config.WithProjectID("seed-project"), config.WithComputeEngine(engine)))

	original, err := provider.RunInstances(ctx, nativeSeedConfig("original", "us-central1-a"), 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := provider.StopInstances(ctx, []string{original[0].ID}); err != nil {
		t.Fatal(err)
	}

	blocked := portableSeedConfig("web")
	blocked.ImageID = "blocked"
	result := make(chan error, 1)
	go func() {
		_, err := provider.RunInstances(seedctx.WithInstanceNames(ctx), blocked, 2)
		result <- err
	}()

	select {
	case <-engine.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("blocked launch did not reach provider")
	}

	done := make(chan error, 1)
	go func() {
		if _, err := provider.RunInstances(ctx, nativeSeedConfig("web-2", "us-central1-a"), 1); !cerrors.IsAlreadyExists(err) {
			done <- errors.New("second batch name was not reserved")
			return
		}
		if _, err := provider.RunInstances(ctx, nativeSeedConfig("web", ""), 1); !cerrors.IsAlreadyExists(err) {
			done <- errors.New("unscoped zone ignored reserved name")
			return
		}
		if _, err := provider.RunInstances(scope.AllProjects(ctx), nativeSeedConfig("web", "us-central1-a"), 1); !cerrors.IsAlreadyExists(err) {
			done <- errors.New("all-project lookup ignored reserved name")
			return
		}
		if err := provider.RenameInstanceGCP(ctx, original[0].ID, "original", "web"); !cerrors.IsAlreadyExists(err) {
			done <- errors.New("rename ignored reserved name")
			return
		}
		if _, err := provider.RunInstances(scope.WithProject(ctx, "other"), nativeSeedConfig("web", "us-central1-a"), 1); err != nil {
			done <- err
			return
		}
		if _, err := provider.RunInstances(ctx, nativeSeedConfig("web", "us-central1-b"), 1); err != nil {
			done <- err
			return
		}
		if _, err := provider.RunInstances(ctx, nativeSeedConfig("unrelated", "us-central1-a"), 1); err != nil {
			done <- err
			return
		}
		done <- nil
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("name checks blocked on engine provision")
	}

	engine.release <- struct{}{}
	if err := <-result; err == nil || !strings.Contains(err.Error(), "test provision failure") {
		t.Fatalf("expected provision failure, got %v", err)
	}
	if _, err := provider.RunInstances(seedctx.WithInstanceNames(ctx), portableSeedConfig("web"), 2); err != nil {
		t.Fatalf("failed launch leaked reservation: %v", err)
	}
}

func TestNativeNameCannotCreateMultipleInstances(t *testing.T) {
	provider := compute.New(config.NewOptions())
	ctx := t.Context()
	cfg := nativeSeedConfig("explicit", "us-central1-a")
	if _, err := provider.RunInstances(ctx, cfg, 2); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("explicit name with count 2: got %v, want InvalidArgument", err)
	}
	vms, err := provider.DescribeInstances(ctx, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(vms) != 0 {
		t.Fatalf("rejected batch left %d VMs", len(vms))
	}
	if _, err := provider.RunInstances(ctx, cfg, 1); err != nil {
		t.Fatalf("single native instance failed: %v", err)
	}
}
