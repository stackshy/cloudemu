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
	// DiskByID returns the managed disk an ARM id names.
	DiskByID(ctx context.Context, id string) (*VolumeInfo, error)
	// SnapshotSource returns the volume a snapshot of sourceID is taken from. An
	// id that is no ARM disk id is returned as it is.
	SnapshotSource(ctx context.Context, sourceID string) (volumeID string, err error)
	// ImageSource returns the part of the image configuration src decides.
	ImageSource(ctx context.Context, src AzureImageSource) (ImageConfig, error)
}

// AzureNamedVMs finds a virtual machine by its ARM name. Case does not matter,
// an empty resource group matches every group and a deleted machine is NotFound.
type AzureNamedVMs interface {
	FindVM(ctx context.Context, resourceGroup, name string) (*Instance, error)
}

// AzureScopedSSHKeys are the calls on an SSH public key, whose name is unique
// within its resource group. Each returns NotFound when there is none.
type AzureScopedSSHKeys interface {
	GetKeyPairScoped(ctx context.Context, subscription, resourceGroup, name string) (*KeyPairInfo, error)
	// UpdateKeyPairScoped updates the key and/or replaces its tags. A nil
	// publicKey leaves the stored key material unchanged and is not
	// validated; the stored publicKey tag always records the key material
	// current at write time, never a stale caller-supplied snapshot.
	UpdateKeyPairScoped(
		ctx context.Context, subscription, resourceGroup, name string, publicKey *string, tags map[string]string,
	) (*KeyPairInfo, error)
	// CreateOrUpdateKeyPairScoped is the ARM PUT create-or-update as one
	// provider operation: it validates a non-nil publicKey before mutating
	// anything, then creates the key or replaces the existing one — key
	// material and tags — in place. A nil publicKey carries no key
	// material: a create stores none, and a replace drops any previously
	// supplied key, matching what a PUT without properties.publicKey
	// returns. A refused call leaves a stored key exactly as it was.
	CreateOrUpdateKeyPairScoped(
		ctx context.Context, subscription, resourceGroup, name string, publicKey *string, tags map[string]string,
	) (*KeyPairInfo, error)
	GenerateKeyPairScoped(ctx context.Context, subscription, resourceGroup, name string) (*KeyPairInfo, error)
	// GenerateKeyPairOfType is GenerateKeyPairScoped for a key of the given
	// encryption type, "RSA" or "Ed25519". Any other type is InvalidArgument.
	GenerateKeyPairOfType(ctx context.Context, subscription, resourceGroup, name, encryptionType string) (*KeyPairInfo, error)
	DeleteKeyPairScoped(ctx context.Context, subscription, resourceGroup, name string) error
}
