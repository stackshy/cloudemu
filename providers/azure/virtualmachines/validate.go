package virtualmachines

import (
	"cmp"
	"context"
	"fmt"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

var (
	_ driver.AzureVMDeployment = (*Mock)(nil)
	_ driver.AzureLocations    = (*Mock)(nil)
)

const (
	createOptionAttach    = "Attach"
	createOptionFromImage = "FromImage"
	diskARMNameTag        = "cloudemu:azureDiskName"
	diskRGTag             = "cloudemu:azureRG"
	diskSubTag            = "cloudemu:azureSub"
	defaultCapturePrefix  = "captured"
	defaultOSType         = osTypeLinux
)

// ResourceLocation returns requested, or the default region when it is empty.
//
//cloudemu:nointercept reads no state, so there is nothing to record or fail
func (*Mock) ResourceLocation(requested string) string {
	return cmp.Or(requested, defaultLocation)
}

// CreateVM creates the virtual machine of an ARM PUT. A VM of that name in the
// resource group is returned as it is, with created false.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) CreateVM(ctx context.Context, put driver.AzureVMPut) (*driver.Instance, bool, error) {
	if err := validateVMBody(&put.Body); err != nil {
		return nil, false, err
	}

	if vm, err := m.FindVM(ctx, put.Config.ResourceGroup, put.Name); err == nil {
		return vm, false, nil
	}

	instances, err := m.RunInstances(ctx, put.Config, 1)
	if err != nil {
		return nil, false, err
	}

	return &instances[0], true, nil
}

// validateVMBody checks the properties Compute requires on a VM PUT: a size, a
// storage profile with an image or an attached OS disk, an osProfile for a
// marketplace image, and a network configuration.
func validateVMBody(b *driver.AzureVMBody) error {
	if b.ScaleSetID != "" {
		return nil
	}

	if target := missingProperty(b); target != "" {
		return cerrors.New(cerrors.InvalidArgument, "Required parameter '"+target+"' is missing (null).")
	}

	return nil
}

func missingProperty(b *driver.AzureVMBody) string {
	attached := strings.EqualFold(b.OSDiskCreateOption, createOptionAttach)

	switch {
	case !b.HasSize:
		return "hardwareProfile.vmSize"
	case !b.HasStorageProfile:
		return "storageProfile"
	case !attached && !b.HasImageReference:
		return "storageProfile.imageReference"
	// An image named by id may be specialized, so it needs no osProfile.
	case !attached && b.ImageReferenceID == "" && !b.HasOSProfile:
		return "osProfile"
	case !b.HasNetworkConfig:
		return "networkProfile.networkInterfaces"
	}

	return ""
}

// CreateVMDisk makes the disk one storageProfile entry of the VM instanceID asks
// to create, in the VM's region, an OS disk as FromImage when it names no create
// option. An Attach creates nothing and returns "", but has to name its disk.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) CreateVMDisk(ctx context.Context, instanceID string, disk driver.AzureVMDisk) (string, error) {
	if strings.EqualFold(disk.CreateOption, createOptionAttach) {
		return "", checkAttachedDisk(&disk)
	}

	name, createOption := disk.Name, disk.CreateOption
	if disk.OSDisk {
		name = cmp.Or(name, disk.VMName+"_osdisk")
		createOption = cmp.Or(createOption, createOptionFromImage)
	} else {
		name = cmp.Or(name, fmt.Sprintf("%s_datadisk_%d", disk.VMName, disk.LUN))
	}

	var location string
	if inst, ok := m.instances.Get(instanceID); ok {
		location = toInstance(inst).Region
	}

	vol, err := m.CreateVolume(ctx, driver.VolumeConfig{
		Size:       disk.SizeGB,
		VolumeType: disk.StorageType,
		Location:   location,
		Tags:       vmDiskTags(name, disk.ResourceGroup, disk.Subscription, createOption),
	})
	if err != nil {
		return "", err
	}

	return vol.ID, nil
}

// checkAttachedDisk requires the managed disk an Attach names.
func checkAttachedDisk(disk *driver.AzureVMDisk) error {
	switch {
	case disk.ManagedDiskID != "":
		return nil
	case disk.OSDisk:
		return cerrors.New(cerrors.InvalidArgument, "osDisk createOption Attach requires managedDisk.id")
	}

	return cerrors.Newf(cerrors.InvalidArgument, "dataDisk lun %d: createOption Attach requires managedDisk.id", disk.LUN)
}

// vmDiskTags is the bookkeeping of a disk made for a VM.
func vmDiskTags(name, resourceGroup, subscription, createOption string) map[string]string {
	tags := map[string]string{diskARMNameTag: name}

	for k, v := range map[string]string{diskRGTag: resourceGroup, diskSubTag: subscription, createOptionTag: createOption} {
		if v != "" {
			tags[k] = v
		}
	}

	return tags
}

// CaptureDisk fills in the VHD prefix and OS type of a capture template.
func (m *Mock) CaptureDisk(_ context.Context, instanceID, vhdPrefix string) (driver.AzureCapturedDisk, error) {
	inst, ok := m.instances.Get(instanceID)
	if !ok {
		return driver.AzureCapturedDisk{}, cerrors.Newf(cerrors.NotFound, "VM %q not found", instanceID)
	}

	return driver.AzureCapturedDisk{
		Prefix: cmp.Or(vhdPrefix, defaultCapturePrefix),
		OSType: cmp.Or(inst.OSType, defaultOSType),
	}, nil
}
