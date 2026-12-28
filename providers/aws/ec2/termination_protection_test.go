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
