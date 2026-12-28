package compute

import (
	"context"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// Internal tags round-tripping disk fields the driver model does not carry.
const (
	gcpDiskSourceSnapshotTag = "cloudemu:gcpDiskSourceSnapshot"
	gcpDiskDescriptionTag    = "cloudemu:gcpDiskDescription"
)

func atoiOrZero(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0
	}

	return n
}

// diskSizeFromSource picks a new disk's size. A requested size may not be
// smaller than its source. Without one the disk takes the source's size, or
// the disk type's default when it is blank.
func diskSizeFromSource(requested, sourceGb int, hasSource bool, diskType string) (int, error) {
	switch {
	case requested > 0 && requested < sourceGb:
		return 0, cerrors.Newf(cerrors.InvalidArgument,
			"Invalid value for field 'resource.sizeGb': '%d'. Requested disk size cannot be smaller than the source size (%d GB).",
			requested, sourceGb)
	case requested > 0:
		return requested, nil
	case sourceGb > 0:
		return sourceGb, nil
	case hasSource:
		return defaultImageSizeGb, nil
	}

	t, ok := computedriver.FindGCPDiskType(diskType)
	if !ok {
		return defaultImageSizeGb, nil
	}

	return t.DefaultSizeGb, nil
}

// newDiskSizeGb validates a disks.insert body and returns the new disk's size.
func (h *Handler) newDiskSizeGb(ctx context.Context, req *diskRequest, project, zone string) (int, error) {
	if err := computedriver.ValidateGCPResourceName(req.Name); err != nil {
		return 0, err
	}

	if err := checkDiskType(req.Type, project, zone); err != nil {
		return 0, err
	}

	sourceGb, err := h.sourceImageSizeGb(ctx, project, req.SourceImage)
	if err != nil {
		return 0, err
	}

	if req.SourceSnapshot != "" {
		sourceGb, err = h.sourceSnapshotSizeGb(ctx, project, req.SourceSnapshot)
		if err != nil {
			return 0, err
		}
	}

	hasSource := req.SourceImage != "" || req.SourceSnapshot != ""

	return diskSizeFromSource(int(req.SizeGb), sourceGb, hasSource, lastSegment(req.Type))
}

func (h *Handler) sourceSnapshotSizeGb(ctx context.Context, project, ref string) (int, error) {
	ctx, project = refScope(ctx, project, ref)
	name := lastSegment(ref)

	snap, err := findSnapshotByName(ctx, h.compute, name)
	if cerrors.IsNotFound(err) {
		return 0, resourceNotFound("projects/" + project + "/global/snapshots/" + name)
	}

	if err != nil {
		return 0, err
	}

	return snap.Size, nil
}
