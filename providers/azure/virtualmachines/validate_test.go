package virtualmachines

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

func completeBody() driver.AzureVMBody {
	return driver.AzureVMBody{
		HasSize: true, HasStorageProfile: true, HasImageReference: true,
		HasOSProfile: true, HasNetworkConfig: true,
	}
}

func TestCheckVMBody(t *testing.T) {
	m := newTestMock()

	if err := m.CheckVMBody(completeBody()); err != nil {
		t.Errorf("a complete body: %v", err)
	}

	tests := []struct {
		missing string
		drop    func(*driver.AzureVMBody)
	}{
		{"hardwareProfile.vmSize", func(b *driver.AzureVMBody) { b.HasSize = false }},
		{"storageProfile", func(b *driver.AzureVMBody) { b.HasStorageProfile = false }},
		{"storageProfile.imageReference", func(b *driver.AzureVMBody) { b.HasImageReference = false }},
		{"osProfile", func(b *driver.AzureVMBody) { b.HasOSProfile = false }},
		{"networkProfile.networkInterfaces", func(b *driver.AzureVMBody) { b.HasNetworkConfig = false }},
	}

	for _, tt := range tests {
		body := completeBody()
		tt.drop(&body)

		err := m.CheckVMBody(body)
		want := "Required parameter '" + tt.missing + "' is missing (null)."

		if !cerrors.IsInvalidArgument(err) || cerrors.Message(err) != want {
			t.Errorf("CheckVMBody without %s: %v, want %q", tt.missing, err, want)
		}
	}
}

func TestVMDiskConfig(t *testing.T) {
	m := newTestMock()

	for _, tt := range []struct {
		disk                 driver.AzureVMDisk
		name, option, errMsg string
	}{
		{disk: driver.AzureVMDisk{VMName: "vm1", OSDisk: true}, name: "vm1_osdisk", option: "FromImage"},
		{disk: driver.AzureVMDisk{VMName: "vm1", LUN: 2, CreateOption: "Empty", SizeGB: 4}, name: "vm1_datadisk_2", option: "Empty"},
		{disk: driver.AzureVMDisk{OSDisk: true, CreateOption: "Attach"}, errMsg: "osDisk createOption Attach requires managedDisk.id"},
		{
			disk:   driver.AzureVMDisk{LUN: 3, CreateOption: "attach"},
			errMsg: "dataDisk lun 3: createOption Attach requires managedDisk.id",
		},
	} {
		cfg, err := m.VMDiskConfig(tt.disk)
		if tt.errMsg != "" {
			if !cerrors.IsInvalidArgument(err) || cerrors.Message(err) != tt.errMsg {
				t.Errorf("VMDiskConfig(%+v): %v, want %q", tt.disk, err, tt.errMsg)
			}

			continue
		}

		if err != nil {
			t.Fatal(err)
		}

		if got := cfg.Tags; got[diskARMNameTag] != tt.name || got[createOptionTag] != tt.option {
			t.Errorf("disk tags = %v, want name %s option %s", got, tt.name, tt.option)
		}
	}
}

func TestCaptureDiskAndLocationDefaults(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vms, err := m.RunInstances(ctx, driver.InstanceConfig{InstanceType: "Standard_B1s"}, 1)
	if err != nil {
		t.Fatal(err)
	}

	if vms[0].Region != "eastus" {
		t.Errorf("region = %q, want eastus", vms[0].Region)
	}

	got, err := m.CaptureDisk(ctx, vms[0].ID, "")
	if err != nil || got != (driver.AzureCapturedDisk{Prefix: "captured", OSType: "Linux"}) {
		t.Errorf("CaptureDisk = %+v, %v", got, err)
	}

	if _, err := m.CaptureDisk(ctx, "none", ""); !cerrors.IsNotFound(err) {
		t.Errorf("CaptureDisk of no VM: %v, want NotFound", err)
	}

	if m.ResourceLocation("") != "eastus" || m.ResourceLocation("westus") != "westus" {
		t.Error("ResourceLocation does not default to eastus")
	}
}
