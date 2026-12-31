package driver

import "context"

// AzureVMBody is what the body of an ARM PUT on a virtual machine says about
// the properties Compute requires.
type AzureVMBody struct {
	// ScaleSetID is set for a Flex scale set member, which takes its model
	// from the scale set.
	ScaleSetID         string
	HasSize            bool
	HasStorageProfile  bool
	HasImageReference  bool
	ImageReferenceID   string
	HasOSProfile       bool
	OSDiskCreateOption string
	HasNetworkConfig   bool
}

// AzureVMDisk is one disk of a virtual machine's storageProfile.
type AzureVMDisk struct {
	VMName        string
	ResourceGroup string
	Subscription  string
	OSDisk        bool
	// LUN is the slot of a data disk.
	LUN int
	// Location is the region of the VM, which its disks share.
	Location      string
	Name          string
	CreateOption  string
	ManagedDiskID string
	SizeGB        int
	StorageType   string
}

// AzureCapturedDisk is what the capture template says about the OS disk.
type AzureCapturedDisk struct {
	Prefix string
	OSType string
}

// AzureVMDeployment are the rules of an ARM virtual machine call that a plain
// RunInstances or CreateVolume does not carry. The calls change nothing: the
// VM and its disks are still made with RunInstances and CreateVolume.
type AzureVMDeployment interface {
	// CheckVMBody refuses a body without a required property.
	CheckVMBody(body AzureVMBody) error
	// VMDiskConfig is the volume to create for one disk of a VM. An Attach
	// creates none and gets the zero value, but has to name its managed disk.
	VMDiskConfig(disk AzureVMDisk) (VolumeConfig, error)
	// CaptureDisk fills in the VHD prefix and OS type of a capture template.
	CaptureDisk(ctx context.Context, instanceID, vhdPrefix string) (AzureCapturedDisk, error)
}

// AzureLocations knows the region an Azure resource is in.
type AzureLocations interface {
	// ResourceLocation returns requested, or the default region when it is empty.
	ResourceLocation(requested string) string
}

// ResourceLocationOf is ResourceLocation of a driver that knows Azure regions.
// Any other driver gives requested back.
func ResourceLocationOf(c any, requested string) string {
	if regions, ok := c.(AzureLocations); ok {
		return regions.ResourceLocation(requested)
	}

	return requested
}
