package ec2

import (
	"context"
	"fmt"
	"slices"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// State and progress of a finished snapshot.
const (
	snapshotCompleted = "completed"
	snapshotDone      = "100%"
)

// ImportSnapshot stores a copy of a snapshot that may come from another Region,
// under a new id. AWS Backup copy jobs use it.
//
//cloudemu:nointercept AWS Backup calls it on the Mock, no caller does
func (m *Mock) ImportSnapshot(
	_ context.Context, src *driver.SnapshotInfo, description string, tags map[string]string,
) *driver.SnapshotInfo {
	snap := &driver.SnapshotInfo{
		ID:          fmt.Sprintf("snap-%012d", m.snapCounter.Add(1)),
		VolumeID:    copiedSnapshotVolumeID,
		State:       snapshotCompleted,
		Description: description,
		Size:        src.Size,
		CreatedAt:   m.opts.Clock.Now().UTC().Format(time.RFC3339),
		Tags:        copyTags(tags),
		OwnerID:     m.opts.AccountID,
		Progress:    snapshotDone,
		Encrypted:   src.Encrypted,
	}

	m.snapshots.Set(snap.ID, snap)

	out := *snap
	out.Tags = copyTags(snap.Tags)

	return &out
}

// ImportImageFrom copies an AMI and the snapshots behind it from src, which may
// serve another Region. AWS Backup copy jobs use it.
//
//cloudemu:nointercept AWS Backup calls it on the Mock, no caller does
func (m *Mock) ImportImageFrom(
	ctx context.Context, src *Mock, imageID, name string, tags map[string]string,
) (*driver.ImageInfo, error) {
	orig, ok := src.images.Get(imageID)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "image %q not found", imageID)
	}

	img := *orig
	img.ID = fmt.Sprintf("ami-%012d", m.amiCounter.Add(1))
	img.Name = name
	img.CreatedAt = m.opts.Clock.Now().UTC().Format(time.RFC3339)
	img.OwnerID = m.opts.AccountID
	img.LaunchPermissions = nil
	img.Tags = copyTags(tags)
	img.BlockDeviceMappings = slices.Clone(orig.BlockDeviceMappings)

	for i := range img.BlockDeviceMappings {
		snap, found := src.snapshots.Get(img.BlockDeviceMappings[i].SnapshotID)
		if !found {
			continue
		}

		img.BlockDeviceMappings[i].SnapshotID = m.ImportSnapshot(ctx, snap, "Copied for "+img.ID, tags).ID
	}

	m.images.Set(img.ID, &img)

	out := img
	out.Tags = copyTags(img.Tags)
	out.BlockDeviceMappings = slices.Clone(img.BlockDeviceMappings)

	return &out, nil
}
