package compute

import (
	"errors"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// TestFrozenViewIsolatedFromWrites: writes after a snapshot is frozen do not
// change what it encodes to, and need not wait for the encoding.
func TestFrozenViewIsolatedFromWrites(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()

	vms, err := m.RunInstances(ctx, driver.InstanceConfig{ImageID: "i", InstanceType: "small", Tags: map[string]string{"env": "before"}}, 1)
	if err != nil {
		t.Fatal(err)
	}

	vol, err := m.CreateVolume(ctx, driver.VolumeConfig{Size: 10, Tags: map[string]string{"env": "before"}})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := m.CreateAutoScalingGroup(ctx, driver.AutoScalingGroupConfig{Name: "g", MinSize: 1, MaxSize: 3, DesiredCapacity: 1}); err != nil {
		t.Fatal(err)
	}

	err = snapshottest.Isolated(ctx, m, func() error {
		if _, err := m.RunInstances(ctx, driver.InstanceConfig{ImageID: "i", InstanceType: "small"}, 1); err != nil {
			return err
		}

		return errors.Join(
			m.AttachVolume(ctx, vol.ID, vms[0].ID, "/dev/sdf"),
			m.StopInstances(ctx, []string{vms[0].ID}),
			m.ModifyInstance(ctx, vms[0].ID, driver.ModifyInstanceInput{Tags: map[string]string{"env": "after"}}),
			m.SetDesiredCapacity(ctx, "g", 2),
			m.PutScalingPolicy(ctx, driver.ScalingPolicy{Name: "p", AutoScalingGroup: "g", PolicyType: "SimpleScaling", ScalingAdjustment: 1}),
		)
	})
	if err != nil {
		t.Fatal(err)
	}
}
