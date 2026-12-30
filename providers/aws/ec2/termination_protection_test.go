package ec2

import (
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// TestLaunchWithTerminationProtection: an instance launched with
// DisableAPITermination cannot be terminated until the attribute is off.
func TestLaunchWithTerminationProtection(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()

	out, err := m.RunInstances(ctx, driver.InstanceConfig{
		ImageID: "ami-1", InstanceType: "t3.micro", DisableAPITermination: true,
	}, 1)
	requireNoError(t, err)

	ids := []string{out[0].ID}

	if err := m.TerminateInstances(ctx, ids); !cerrors.IsPermissionDenied(err) {
		t.Fatalf("TerminateInstances = %v, want PermissionDenied", err)
	}

	requireNoError(t, m.SetInstanceAttribute(ctx, ids[0], "disableApiTermination", "false"))
	requireNoError(t, m.TerminateInstances(ctx, ids))
}

// TestTerminationProtectionScope: DisableApiTermination stops TerminateInstances. A
// scale-in, a forced delete of the group and a canceled spot request go on.
func TestTerminationProtectionScope(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()

	protect := func(id string) {
		t.Helper()
		requireNoError(t, m.SetInstanceAttribute(ctx, id, "disableApiTermination", "true"))
		assertEqual(t, true, cerrors.IsPermissionDenied(m.TerminateInstances(ctx, []string{id})))
	}
	gone := func(id string) {
		t.Helper()

		got, err := m.DescribeInstances(ctx, []string{id}, nil)
		requireNoError(t, err)
		assertEqual(t, driver.StateTerminated, got[0].State)
	}

	asg, err := m.CreateAutoScalingGroup(ctx, driver.AutoScalingGroupConfig{Name: "g", MaxSize: 2, DesiredCapacity: 2})
	requireNoError(t, err)
	protect(asg.InstanceIDs[0])
	protect(asg.InstanceIDs[1])

	requireNoError(t, m.SetDesiredCapacity(ctx, "g", 1))
	gone(asg.InstanceIDs[1])
	requireNoError(t, m.DeleteAutoScalingGroup(ctx, "g", true))
	gone(asg.InstanceIDs[0])

	spot, err := m.RequestSpotInstances(ctx, driver.SpotRequestConfig{InstanceConfig: defaultConfig(), MaxPrice: 1, Count: 1, Type: "one-time"})
	requireNoError(t, err)
	protect(spot[0].InstanceID)
	requireNoError(t, m.CancelSpotRequests(ctx, []string{spot[0].ID}))
	gone(spot[0].InstanceID)
}
