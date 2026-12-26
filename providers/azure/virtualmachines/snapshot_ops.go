package virtualmachines

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

var _ driver.AzureSnapshotController = (*Mock)(nil)

// UpdateSnapshot applies an ARM Snapshots PATCH: tags are replaced wholesale
// (resource-level tag updates replace, they do not merge) and a non-zero
// sizeGB grows the snapshot. Shrinking is rejected like it is for disks.
func (m *Mock) UpdateSnapshot(_ context.Context, id string, tags map[string]string, sizeGB int) (*driver.SnapshotInfo, error) {
	var result *driver.SnapshotInfo

	found, err := m.snapshots.Mutate(id, func(p **driver.SnapshotInfo) error {
		snap := *p

		if err := validateDiskResize(snap.Size, sizeGB); err != nil {
			return err
		}

		if sizeGB != 0 {
			snap.Size = sizeGB
		}

		if tags != nil {
			snap.Tags = copyTags(tags)
		}

		result = snap.Clone()

		return nil
	})
	if !found {
		return nil, cerrors.Newf(cerrors.NotFound, "snapshot %q not found", id)
	}

	if err != nil {
		return nil, err
	}

	return result, nil
}

// GrantSnapshotAccess issues a time-bounded SAS URI for exporting a snapshot
// (ARM Snapshots beginGetAccess).
func (m *Mock) GrantSnapshotAccess(_ context.Context, id, access string, durationSeconds int) (string, error) {
	if _, ok := m.snapshots.Get(id); !ok {
		return "", cerrors.Newf(cerrors.NotFound, "snapshot %q not found", id)
	}

	sas := m.issueSAS(id, access, durationSeconds)
	m.diskAccess.Set(id, sas)

	return sas, nil
}

// RevokeSnapshotAccess revokes any SAS previously granted on the snapshot
// (ARM Snapshots endGetAccess).
func (m *Mock) RevokeSnapshotAccess(_ context.Context, id string) error {
	if _, ok := m.snapshots.Get(id); !ok {
		return cerrors.Newf(cerrors.NotFound, "snapshot %q not found", id)
	}

	m.diskAccess.Delete(id)

	return nil
}
