package driver

import "context"

// OCIBlockVolumes are the block volume requests with a source or a performance
// level.
type OCIBlockVolumes interface {
	CreateVolumeFrom(ctx context.Context, cfg VolumeConfig, source OCISourceDetails) (*VolumeInfo, error)
	UpdateBlockVolume(ctx context.Context, id string, upd OCIUpdate, sizeInGBs, vpusPerGB int) (*VolumeInfo, error)
}

// OCIVolumeAttachments are volume attachments, which OCI gives an OCID.
type OCIVolumeAttachments interface {
	AttachVolumeToInstance(ctx context.Context, spec OCIVolumeAttachment) (*OCIVolumeAttachment, error)
	GetVolumeAttachment(ctx context.Context, id string) (*OCIVolumeAttachment, error)
	ListVolumeAttachments(
		ctx context.Context, compartmentID, instanceID, volumeID string,
	) ([]OCIVolumeAttachment, error)
	DetachVolumeAttachment(ctx context.Context, id string) error
}
