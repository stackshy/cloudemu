package driver

import "context"

// AzureDiskCreation is the creationData of a managed disk. A disk without a
// create option is an empty one, and an empty disk needs a size. A copy without
// a size has that of its source.
type AzureDiskCreation struct {
	CreateOption string
	// SourceID is the ARM id of the disk or snapshot to copy, or a blob URI.
	SourceID string
}

// AzureImageSource is what a managed image is made from: a virtual machine, or
// the snapshot or managed disk with the operating system. The first one set
// counts, and each is an ARM id.
type AzureImageSource struct {
	VirtualMachineID string
	SnapshotID       string
	DiskID           string
	// ResourceGroup is the group a disk has to be in.
	ResourceGroup string
	OSType        string
	OSState       string
	// DiskSizeGB is the size of an image whose source has none.
	DiskSizeGB int
}

// AzureNamedStorage are the Azure calls that find a disk, snapshot or image by
// what ARM knows of it. Each returns NotFound when there is none.
type AzureNamedStorage interface {
	FindDisk(ctx context.Context, resourceGroup, name string) (*VolumeInfo, error)
	FindSnapshot(ctx context.Context, resourceGroup, name string) (*SnapshotInfo, error)
	FindImage(ctx context.Context, resourceGroup, name string) (*ImageInfo, error)
	// SnapshotSource returns the volume a snapshot of sourceID is taken from. An
	// id that is no ARM disk id is returned as it is.
	SnapshotSource(ctx context.Context, sourceID string) (volumeID string, err error)
	// ImageSource returns the part of the image configuration src decides.
	ImageSource(ctx context.Context, src AzureImageSource) (ImageConfig, error)
}

// AzureScopedSSHKeys are the calls on an SSH public key, whose name is unique
// within its resource group. Each returns NotFound when there is none.
type AzureScopedSSHKeys interface {
	GetKeyPairScoped(ctx context.Context, subscription, resourceGroup, name string) (*KeyPairInfo, error)
	UpdateKeyPairScoped(
		ctx context.Context, subscription, resourceGroup, name string, publicKey *string, tags map[string]string,
	) (*KeyPairInfo, error)
	GenerateKeyPairScoped(ctx context.Context, subscription, resourceGroup, name string) (*KeyPairInfo, error)
	DeleteKeyPairScoped(ctx context.Context, subscription, resourceGroup, name string) error
}
