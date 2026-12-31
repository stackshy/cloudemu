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

// CheckVMBody checks the properties Compute requires on a VM PUT: a size, a
// storage profile with an image or an attached OS disk, an osProfile for a
// marketplace image, and a network configuration.
//
//cloudemu:nointercept reads no state; RunInstances of the same request is wrapped
func (*Mock) CheckVMBody(body driver.AzureVMBody) error {
	return validateVMBody(&body)
}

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

// VMDiskConfig is the volume one storageProfile entry of a VM asks to create,
// an OS disk as FromImage when it names no create option. An Attach creates
// nothing and gets the zero value, but has to name its disk.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
//cloudemu:nointercept reads no state; CreateVolume of the same disk is wrapped
func (*Mock) VMDiskConfig(disk driver.AzureVMDisk) (driver.VolumeConfig, error) {
	if strings.EqualFold(disk.CreateOption, createOptionAttach) {
		return driver.VolumeConfig{}, checkAttachedDisk(&disk)
	}

	name, createOption := disk.Name, disk.CreateOption
	if disk.OSDisk {
		name = cmp.Or(name, disk.VMName+"_osdisk")
		createOption = cmp.Or(createOption, createOptionFromImage)
	} else {
		name = cmp.Or(name, fmt.Sprintf("%s_datadisk_%d", disk.VMName, disk.LUN))
	}

	return driver.VolumeConfig{
		Size:       disk.SizeGB,
		VolumeType: disk.StorageType,
		Location:   disk.Location,
		Tags:       vmDiskTags(name, disk.ResourceGroup, disk.Subscription, createOption),
	}, nil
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
//
//cloudemu:nointercept a read for the capture template, after FindVM and CheckCapture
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
