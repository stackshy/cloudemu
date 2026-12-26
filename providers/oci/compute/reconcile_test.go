package compute_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// TestReconcileProvisionsEngineBackedResources: a restored instance boots again
// with its user data, a terminated one does not.
func TestReconcileProvisionsEngineBackedResources(t *testing.T) {
	made, again := &enginetest.Recorder{}, &enginetest.Recorder{Host: "127.0.0.2"}
	from, to := newEngineFixture(t, made.Compute()), newEngineFixture(t, again.Compute())

	instances, err := from.compute.RunInstances(from.ctx, driver.InstanceConfig{
		ImageID: from.image, InstanceType: shape, SubnetID: from.subnet, UserData: "#!/bin/sh",
	}, 2)
	if err != nil {
		t.Fatal(err)
	}

	if err := from.compute.TerminateInstances(from.ctx, []string{instances[1].ID}); err != nil {
		t.Fatal(err)
	}

	enginetest.CheckReconcile(t, from.compute, to.compute, again,
		config.ComputeProvisionRequest{InstanceID: instances[0].ID, ImageID: from.image, BootScript: []byte("#!/bin/sh")})

	got, err := to.compute.DescribeInstances(to.ctx, []string{instances[0].ID}, nil)
	if err != nil || len(got) != 1 || got[0].PrivateIP != again.Host {
		t.Errorf("instance = %+v, %v, want private IP %s", got, err, again.Host)
	}
}
