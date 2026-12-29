package driver

import "context"

// OCIVolumeGroups are sets of volumes that are managed as one.
type OCIVolumeGroups interface {
	CreateVolumeGroup(ctx context.Context, spec OCIVolumeGroup) (*OCIVolumeGroup, error)
	GetVolumeGroup(ctx context.Context, id string) (*OCIVolumeGroup, error)
	ListVolumeGroups(ctx context.Context, compartmentID string) ([]OCIVolumeGroup, error)
	UpdateVolumeGroup(ctx context.Context, id string, upd OCIUpdate, volumeIDs []string) (*OCIVolumeGroup, error)
	DeleteVolumeGroup(ctx context.Context, id string) error
}
