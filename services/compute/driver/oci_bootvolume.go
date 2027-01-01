package driver

import "context"

// OCIBootVolumes are boot volumes and their attachments.
type OCIBootVolumes interface {
	CreateBootVolume(ctx context.Context, spec OCIBootVolume) (*OCIBootVolume, error)
	GetBootVolume(ctx context.Context, id string) (*OCIBootVolume, error)
	ListBootVolumes(ctx context.Context, compartmentID string) ([]OCIBootVolume, error)
	UpdateBootVolume(ctx context.Context, id string, upd OCIUpdate, sizeInGBs, vpusPerGB int) (*OCIBootVolume, error)
	DeleteBootVolume(ctx context.Context, id string) error
	ListBootVolumeAttachments(
		ctx context.Context, compartmentID, instanceID, bootVolumeID string,
	) ([]OCIBootVolumeAttachment, error)
	GetBootVolumeAttachment(ctx context.Context, id string) (*OCIBootVolumeAttachment, error)
	AttachBootVolume(
		ctx context.Context, instanceID, bootVolumeID, displayName string,
	) (*OCIBootVolumeAttachment, error)
	DetachBootVolume(ctx context.Context, id string) error
}
