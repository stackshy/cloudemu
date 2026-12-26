package compute

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

var _ driver.GCPSourceDiskResolver = (*Mock)(nil)

// SourceDiskIDGCP maps the sourceDisk of a new snapshot to the ID of the disk in
// the project and zone it names. A reference without a project means a disk of
// project.
func (m *Mock) SourceDiskIDGCP(ctx context.Context, project, sourceDisk string) (string, error) {
	const disks = "/disks/"

	if sourceDisk == "" {
		return "", cerrors.New(cerrors.InvalidArgument, "sourceDisk is required")
	}

	i := strings.LastIndex(sourceDisk, disks)
	if i < 0 {
		return sourceDisk, nil
	}

	// Only zonal disks exist here, so a regional disk URL names no disk.
	zone := zoneOfRef(sourceDisk)
	if zone == "" {
		return "", resourceNotFound(sourceDisk)
	}

	if owner := projectctx.FromPath(sourceDisk); owner != "" {
		project = owner
	}

	name := sourceDisk[i+len(disks):]

	vols, err := m.DescribeVolumes(projectctx.WithProject(ctx, project), nil)
	if err != nil {
		return "", err
	}

	for i := range vols {
		if vols[i].Tags[driver.GCPDiskNameTag] == name && (vols[i].AvailabilityZone == "" || vols[i].AvailabilityZone == zone) {
			return vols[i].ID, nil
		}
	}

	return "", resourceNotFound("projects/" + project + "/zones/" + zone + disks + name)
}
