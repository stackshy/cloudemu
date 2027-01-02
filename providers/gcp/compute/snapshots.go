package compute

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

func (m *Mock) snapshotSizeGb(ctx context.Context, ref string) (int, error) {
	if ref == "" {
		return 0, nil
	}

	ctx, project := m.refScope(ctx, ref)
	name := lastSegment(ref)

	snap, err := m.FindSnapshotGCP(ctx, name)
	if err != nil {
		return 0, notFoundAt("projects/" + project + "/global/snapshots/" + name)
	}

	return snap.Size, nil
}

// NewSnapshotGCP checks a new snapshot and finds its disk.
func (m *Mock) NewSnapshotGCP(ctx context.Context, s *driver.GCPNewSnapshot) (*driver.SnapshotConfig, error) {
	if s.Name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "snapshot name required")
	}

	_, found := m.FindSnapshotGCP(ctx, s.Name)
	if err := nameIsFree(found, "snapshot", s.Name); err != nil {
		return nil, err
	}

	if err := driver.ValidateGCPResourceName(s.Name); err != nil {
		return nil, err
	}

	if err := checkLabels(fieldResourceLabels, s.Labels); err != nil {
		return nil, err
	}

	diskID := s.DiskID
	if diskID == "" {
		var err error
		if diskID, err = m.snapshotDisk(ctx, s.SourceDisk); err != nil {
			return nil, err
		}
	}

	tags := withLabels(s.Labels)
	tags[driver.GCPSnapshotNameTag] = s.Name
	putIfSet(tags, driver.GCPSnapshotSourceDiskTag, s.SourceDisk)

	return &driver.SnapshotConfig{VolumeID: diskID, Description: s.Name, Tags: tags}, nil
}

// snapshotDisk returns the driver id of the disk ref names. A ref that is no
// disk path is taken for the id.
func (m *Mock) snapshotDisk(ctx context.Context, ref string) (string, error) {
	if ref == "" {
		return "", cerrors.New(cerrors.InvalidArgument, "sourceDisk is required")
	}

	_, name, ok := strings.Cut(ref, "/disks/")
	if !ok {
		return ref, nil
	}

	name, _, _ = strings.Cut(name, "/")

	// The disk is looked up in the project and zone the URL names. Only zonal
	// disks exist here, so a regional disk URL names none.
	ctx, project := m.refScope(ctx, ref)
	zone := zoneInPath(ref)

	vol, err := m.FindDiskGCP(ctx, name, zone)

	switch {
	case strings.Contains(ref, "/regions/"):
		return "", notFoundAt(strings.TrimPrefix(ref, "/"))
	case err != nil && zone != "":
		return "", notFoundAt("projects/" + project + "/zones/" + zone + "/disks/" + name)
	case err != nil:
		return "", cerrors.Newf(cerrors.NotFound, "source disk %s not found", name)
	}

	return vol.ID, nil
}

// FindSnapshotGCP returns the snapshot called name.
func (m *Mock) FindSnapshotGCP(ctx context.Context, name string) (*driver.SnapshotInfo, error) {
	for _, snap := range m.snapshots.All() {
		if name != "" && snap.Tags[driver.GCPSnapshotNameTag] == name && m.visible(ctx, snap.Tags) {
			return snap.Clone(), nil
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound, "snapshot %s not found", name)
}

// sourceSnapshotID returns the id of the snapshot ref names, or "" when there
// is none.
func (m *Mock) sourceSnapshotID(ctx context.Context, ref string) string {
	if ref == "" {
		return ""
	}

	ctx, _ = m.refScope(ctx, ref)

	snap, err := m.FindSnapshotGCP(ctx, lastSegment(ref))
	if err != nil {
		return ""
	}

	return snap.ID
}
