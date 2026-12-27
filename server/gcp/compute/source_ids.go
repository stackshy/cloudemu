package compute

import (
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// Internal tags recording the id a source had when the image or disk was
// created from it. The id keeps naming that exact source after the source is
// deleted or recreated under the same name.
const (
	gcpImageSourceDiskIDTag    = "cloudemu:gcpImageSourceDiskID"
	gcpDiskSourceImageIDTag    = "cloudemu:gcpDiskSourceImageID"
	gcpDiskSourceSnapshotIDTag = "cloudemu:gcpDiskSourceSnapshotID"
)

// recordedSourceID returns the source id stored under idTag. A source that is
// not in the emulator has no recorded id and gets a stable one derived from its
// reference.
func recordedSourceID(tags map[string]string, idTag, ref string) string {
	if ref == "" {
		return ""
	}

	return tagOr(tags, idTag, numericID(ref))
}

// sourceDiskID returns the id of the disk ref names, or "" when there is none.
func (h *Handler) sourceDiskID(ctx context.Context, project, ref string) string {
	if ref == "" {
		return ""
	}

	ctx, _ = refScope(ctx, project, ref)

	vol, err := findDiskByName(ctx, h.compute, lastSegment(ref), zoneFromDiskURL(ref))
	if err != nil {
		return ""
	}

	return numericID(vol.ID)
}

// sourceSnapshotID returns the id of the snapshot ref names, or "" when there
// is none.
func (h *Handler) sourceSnapshotID(ctx context.Context, project, ref string) string {
	if ref == "" {
		return ""
	}

	ctx, _ = refScope(ctx, project, ref)

	snap, err := findSnapshotByName(ctx, h.compute, lastSegment(ref))
	if err != nil {
		return ""
	}

	return numericID(snap.ID)
}

// sourceImageID returns the id of the image or image family ref names, or ""
// when there is none.
func (h *Handler) sourceImageID(ctx context.Context, project, ref string) string {
	owner := projectctx.FromPath(ref)
	if public, ok := computedriver.ComputeAs[computedriver.GCPPublicImageCatalog](h.compute); ok && public.IsPublicImageProjectGCP(owner) {
		return publicImageID(owner, lastSegment(canonicalSourceImage(ref)))
	}

	if !strings.Contains(ref, "global/images/") {
		return ""
	}

	ctx, project = refScope(ctx, project, ref)

	img, err := h.ownImage(ctx, project, lastSegment(ref), strings.Contains(ref, "images/family/"))
	if err != nil || img == nil {
		return ""
	}

	return numericID(img.ID)
}
