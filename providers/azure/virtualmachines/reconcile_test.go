package virtualmachines

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// TestReconcileProvisionsEngineBackedResources: a restored
// instance boots again with its boot script, a terminated one does not.
func TestReconcileProvisionsEngineBackedResources(t *testing.T) {
	ctx := t.Context()

	made, again := &enginetest.Recorder{}, &enginetest.Recorder{Host: "127.0.0.2"}
	from, to := New(config.NewOptions(made.Options()...)), New(config.NewOptions(again.Options()...))

	instances, err := from.RunInstances(ctx, driver.InstanceConfig{ImageID: "img-1", InstanceType: "Standard_B2s", UserData: "#!/bin/sh"}, 2)
	if err != nil {
		t.Fatal(err)
	}

	if err := from.TerminateInstances(ctx, []string{instances[1].ID}); err != nil {
		t.Fatal(err)
	}

	enginetest.CheckReconcile(t, from, to, again,
		config.ComputeProvisionRequest{InstanceID: instances[0].ID, ImageID: "img-1", BootScript: []byte("#!/bin/sh")})

	if got, _ := to.instances.Get(instances[0].ID); got.PrivateIP != again.Host {
		t.Errorf("private IP = %q, want %q", got.PrivateIP, again.Host)
	}
}
