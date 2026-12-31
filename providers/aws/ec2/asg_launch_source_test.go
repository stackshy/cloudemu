package ec2

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

func TestCreateAutoScalingGroupNeedsALaunchSource(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	bare := driver.AutoScalingGroupConfig{Name: "bare", MaxSize: 1, DesiredCapacity: 1, RequireLaunchSource: true}
	if _, err := m.CreateAutoScalingGroup(ctx, bare); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("no launch source: %v, want InvalidArgument", err)
	}

	if _, err := m.GetAutoScalingGroup(ctx, "bare"); !cerrors.IsNotFound(err) {
		t.Errorf("the refused group exists: %v", err)
	}

	for name, cfg := range map[string]driver.AutoScalingGroupConfig{
		"configuration": {LaunchConfigurationName: "lc"},
		"template":      {LaunchTemplateID: "lt-1"},
		"instance":      {InstanceID: "i-1"},
		"mixed":         {MixedInstancesPolicy: true},
	} {
		cfg.Name, cfg.MaxSize, cfg.DesiredCapacity, cfg.RequireLaunchSource = name, 1, 1, true
		if _, err := m.CreateAutoScalingGroup(ctx, cfg); err != nil {
			t.Errorf("launch source %s: %v", name, err)
		}
	}

	// A Go caller that requires none may leave them all out.
	plain := driver.AutoScalingGroupConfig{Name: "plain", MaxSize: 1, DesiredCapacity: 1}
	if _, err := m.CreateAutoScalingGroup(ctx, plain); err != nil {
		t.Errorf("no launch source required: %v", err)
	}
}
