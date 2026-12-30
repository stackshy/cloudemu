package ec2

import (
	"context"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/ec2filter"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// The filter names several resource types share.
const (
	filterSnapshotID   = "snapshot-id"
	filterVolumeID     = "volume-id"
	filterStatus       = "status"
	filterOwnerID      = "owner-id"
	filterEncrypted    = "encrypted"
	filterDescription  = "description"
	filterZone         = "availability-zone"
	filterImageID      = "image-id"
	filterName         = "name"
	filterArchitecture = "architecture"
)

var _ driver.FilteredDescriber = (*Mock)(nil)

// checkDescribeFilters refuses a filter the type of resource does not have, as
// AWS does: matching nothing would tell a caller that a resource is gone, and
// matching everything would hand it resources it did not ask for.
func checkDescribeFilters(resource any, filters []driver.DescribeFilter) error {
	for _, f := range filters {
		if _, known := matchDescribeFilter(resource, f); !known {
			return errInvalidFilter(f.Name)
		}
	}

	return nil
}

func matchDescribeFilters(resource any, filters []driver.DescribeFilter) bool {
	for _, f := range filters {
		if matched, _ := matchDescribeFilter(resource, f); !matched {
			return false
		}
	}

	return true
}

// keepMatching returns the items that satisfy every filter.
func keepMatching[T any](items []T, filters []driver.DescribeFilter) []T {
	out := make([]T, 0, len(items))

	for i := range items {
		if matchDescribeFilters(&items[i], filters) {
			out = append(out, items[i])
		}
	}

	return out
}

// DescribeVolumesFiltered implements driver.FilteredDescriber.
//
//cloudemu:name DescribeVolumes
func (m *Mock) DescribeVolumesFiltered(ctx context.Context, ids []string, filters []driver.DescribeFilter) ([]driver.VolumeInfo, error) {
	if err := checkDescribeFilters(&driver.VolumeInfo{}, filters); err != nil {
		return nil, err
	}

	items, err := m.DescribeVolumes(ctx, ids)
	if err != nil {
		return nil, err
	}

	return keepMatching(items, filters), nil
}

// DescribeSnapshotsFiltered implements driver.FilteredDescriber.
//
//cloudemu:name DescribeSnapshots
func (m *Mock) DescribeSnapshotsFiltered(
	ctx context.Context, ids []string, filters []driver.DescribeFilter,
) ([]driver.SnapshotInfo, error) {
	if err := checkDescribeFilters(&driver.SnapshotInfo{}, filters); err != nil {
		return nil, err
	}

	items, err := m.DescribeSnapshots(ctx, ids)
	if err != nil {
		return nil, err
	}

	return keepMatching(items, filters), nil
}

// DescribeImagesFiltered implements driver.FilteredDescriber.
//
//cloudemu:name DescribeImages
func (m *Mock) DescribeImagesFiltered(ctx context.Context, ids []string, filters []driver.DescribeFilter) ([]driver.ImageInfo, error) {
	if err := checkDescribeFilters(&driver.ImageInfo{}, filters); err != nil {
		return nil, err
	}

	items, err := m.DescribeImages(ctx, ids)
	if err != nil {
		return nil, err
	}

	return keepMatching(items, filters), nil
}

func errInvalidFilter(name string) error {
	return cerrors.Newf(cerrors.InvalidArgument, "The filter '%s' is invalid", name)
}

// matchDescribeFilter reports whether resource satisfies f, and whether its type
// has that filter at all.
func matchDescribeFilter(resource any, f driver.DescribeFilter) (matched, known bool) {
	switch x := resource.(type) {
	case *driver.VolumeInfo:
		return matchVolume(x, f)
	case *driver.SnapshotInfo:
		return matchSnapshot(x, f)
	case *driver.ImageInfo:
		return matchImage(x, f)
	default:
		return false, false
	}
}

func matchVolume(v *driver.VolumeInfo, f driver.DescribeFilter) (matched, known bool) {
	switch f.Name {
	case filterVolumeID:
		return ec2filter.Match(f.Values, v.ID), true
	case filterStatus:
		return ec2filter.Match(f.Values, v.State), true
	case filterZone:
		return ec2filter.Match(f.Values, v.AvailabilityZone), true
	case "volume-type":
		return ec2filter.Match(f.Values, v.VolumeType), true
	case filterEncrypted:
		return ec2filter.Match(f.Values, strconv.FormatBool(v.Encrypted)), true
	case filterSnapshotID:
		return ec2filter.Match(f.Values, v.SnapshotID), true
	case "size":
		return ec2filter.Match(f.Values, strconv.Itoa(v.Size)), true
	default:
		return matchVolumeAttachment(v, f)
	}
}

// matchVolumeAttachment matches the attachment.* filters, which an unattached
// volume never satisfies, and the tag filters.
func matchVolumeAttachment(v *driver.VolumeInfo, f driver.DescribeFilter) (matched, known bool) {
	var field string

	switch f.Name {
	case "attachment.device":
		field = v.Device
	case "attachment.instance-id":
		field = v.AttachedTo
	case "attachment.status":
		field = "attached"
	case "attachment.delete-on-termination":
		field = strconv.FormatBool(v.DeleteOnTermination)
	default:
		return matchTagFilter(v.Tags, f)
	}

	return v.AttachedTo != "" && ec2filter.Match(f.Values, field), true
}

func matchSnapshot(s *driver.SnapshotInfo, f driver.DescribeFilter) (matched, known bool) {
	switch f.Name {
	case filterSnapshotID:
		return ec2filter.Match(f.Values, s.ID), true
	case filterVolumeID:
		return ec2filter.Match(f.Values, s.VolumeID), true
	case filterStatus:
		return ec2filter.Match(f.Values, s.State), true
	case filterOwnerID:
		return ec2filter.Match(f.Values, s.OwnerID), true
	case filterEncrypted:
		return ec2filter.Match(f.Values, strconv.FormatBool(s.Encrypted)), true
	case filterDescription:
		return ec2filter.Match(f.Values, s.Description), true
	default:
		return matchTagFilter(s.Tags, f)
	}
}

func matchImage(img *driver.ImageInfo, f driver.DescribeFilter) (matched, known bool) {
	switch f.Name {
	case filterImageID:
		return ec2filter.Match(f.Values, img.ID), true
	case filterName:
		return ec2filter.Match(f.Values, img.Name), true
	case "state":
		return ec2filter.Match(f.Values, img.State), true
	case filterOwnerID:
		return ec2filter.Match(f.Values, img.OwnerID), true
	case filterArchitecture:
		return ec2filter.Match(f.Values, img.Architecture), true
	case "root-device-type":
		return ec2filter.Match(f.Values, img.RootDeviceType), true
	case "virtualization-type":
		return ec2filter.Match(f.Values, img.VirtualizationType), true
	case "hypervisor":
		return ec2filter.Match(f.Values, img.Hypervisor), true
	case "image-type":
		return ec2filter.Match(f.Values, img.ImageType), true
	default:
		return matchTagFilter(img.Tags, f)
	}
}
