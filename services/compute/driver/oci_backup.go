package driver

import "context"

// OCIVolumeBackups are the backups of block and boot volumes.
type OCIVolumeBackups interface {
	CreateVolumeBackup(
		ctx context.Context, volumeID, displayName, backupType string, boot bool, tags map[string]string,
	) (*SnapshotInfo, error)
	UpdateVolumeBackup(ctx context.Context, id string, upd OCIUpdate) (*SnapshotInfo, error)
}
