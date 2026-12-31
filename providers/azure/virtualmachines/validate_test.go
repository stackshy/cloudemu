package virtualmachines

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

func completePut() driver.AzureVMPut {
	return driver.AzureVMPut{
		Name: "vm1",
		Config: driver.InstanceConfig{
			InstanceType: "Standard_B1s", ResourceGroup: "rg",
			Tags: map[string]string{armNameTag: "vm1"},
		},
		Body: driver.AzureVMBody{
			HasSize: true, HasStorageProfile: true, HasImageReference: true,
			HasOSProfile: true, HasNetworkConfig: true,
		},
	}
}

func TestCreateVMRefusesMissingProperties(t *testing.T) {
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
		m := newTestMock()
		put := completePut()
		tt.drop(&put.Body)

		_, _, err := m.CreateVM(context.Background(), put)
		want := "Required parameter '" + tt.missing + "' is missing (null)."

		if !cerrors.IsInvalidArgument(err) || cerrors.Message(err) != want {
			t.Errorf("CreateVM without %s: %v, want %q", tt.missing, err, want)
		}

		if all, _ := m.DescribeInstances(context.Background(), nil, nil); len(all) != 0 {
			t.Errorf("CreateVM without %s left %d instances", tt.missing, len(all))
		}
	}
}

func TestCreateVMKeepsAnExistingVM(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	first, created, err := m.CreateVM(ctx, completePut())
	if err != nil || !created {
		t.Fatalf("first CreateVM: created=%v err=%v", created, err)
	}

	if first.Region != "eastus" {
		t.Errorf("region = %q, want eastus", first.Region)
	}

	again, created, err := m.CreateVM(ctx, completePut())
	if err != nil || created || again.ID != first.ID {
		t.Fatalf("second CreateVM: created=%v err=%v", created, err)
	}
}

func TestCreateVMDisk(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vm, _, err := m.CreateVM(ctx, completePut())
	if err != nil {
		t.Fatal(err)
	}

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
		id, err := m.CreateVMDisk(ctx, vm.ID, tt.disk)
		if tt.errMsg != "" {
			if !cerrors.IsInvalidArgument(err) || cerrors.Message(err) != tt.errMsg {
				t.Errorf("CreateVMDisk(%+v): %v, want %q", tt.disk, err, tt.errMsg)
			}

			continue
		}

		if err != nil {
			t.Fatal(err)
		}

		vols, err := m.DescribeVolumes(ctx, []string{id})
		if err != nil || len(vols) != 1 {
			t.Fatalf("DescribeVolumes(%q): %v %v", id, vols, err)
		}

		if got := vols[0].Tags; got[diskARMNameTag] != tt.name || got[createOptionTag] != tt.option {
			t.Errorf("disk tags = %v, want name %s option %s", got, tt.name, tt.option)
		}
	}
}

func TestCaptureDiskAndLocationDefaults(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vm, _, err := m.CreateVM(ctx, completePut())
	if err != nil {
		t.Fatal(err)
	}

	got, err := m.CaptureDisk(ctx, vm.ID, "")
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
