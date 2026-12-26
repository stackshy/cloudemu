package compute

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	gcecompute "github.com/stackshy/cloudemu/v2/providers/gcp/compute"
	"github.com/stackshy/cloudemu/v2/server/wire/gcplist"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// gcpImageNameTag is the tag we round-trip the image name through.
const gcpImageNameTag = computedriver.GCPImageNameTag

// Internal tags round-tripping the GCP-specific image fields the portable
// compute driver model does not carry, so a read reflects them.
const (
	gcpImageSourceDiskTag     = "cloudemu:gcpImageSourceDisk"
	gcpImageSourceSnapshotTag = "cloudemu:gcpImageSourceSnapshot"
	gcpImageDiskSizeGbTag     = "cloudemu:gcpImageDiskSizeGb"
)

type imageRequest struct {
	Name           string            `json:"name"`
	SourceDisk     string            `json:"sourceDisk,omitempty"`
	SourceSnapshot string            `json:"sourceSnapshot,omitempty"`
	Family         string            `json:"family,omitempty"`
	DiskSizeGb     flexInt           `json:"diskSizeGb,omitempty"`
	Labels         map[string]string `json:"labels,omitempty"`

	SourceImage string        `json:"sourceImage,omitempty"`
	RawDisk     *imageRawDisk `json:"rawDisk,omitempty"`
	Description string        `json:"description,omitempty"`
}

type imageRawDisk struct {
	Source string `json:"source,omitempty"`
}

type imageResponse struct {
	Kind              string                       `json:"kind"`
	ID                string                       `json:"id"`
	Name              string                       `json:"name"`
	Status            string                       `json:"status"`
	SelfLink          string                       `json:"selfLink"`
	SourceDisk        string                       `json:"sourceDisk,omitempty"`
	SourceDiskID      string                       `json:"sourceDiskId,omitempty"`
	SourceSnapshot    string                       `json:"sourceSnapshot,omitempty"`
	Family            string                       `json:"family,omitempty"`
	DiskSizeGb        string                       `json:"diskSizeGb,omitempty"`
	Labels            map[string]string            `json:"labels,omitempty"`
	LabelFingerprint  string                       `json:"labelFingerprint,omitempty"`
	CreationTimestamp string                       `json:"creationTimestamp,omitempty"`
	Description       string                       `json:"description,omitempty"`
	Deprecated        *gcecompute.ImageDeprecation `json:"deprecated,omitempty"`
}

type imageListResponse struct {
	Kind          string          `json:"kind"`
	ID            string          `json:"id"`
	Items         []imageResponse `json:"items"`
	NextPageToken string          `json:"nextPageToken,omitempty"`
	SelfLink      string          `json:"selfLink"`
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) insertImage(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if rp.Scope != gcprest.ScopeGlobal {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "images are global resources")
		return
	}

	var req imageRequest

	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	if req.Name == "" {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "image name required")
		return
	}

	if _, err := findImageByName(r.Context(), h.compute, req.Name); conflictIfExists(w, err, "image "+req.Name+" already exists") {
		return
	}

	if err := gcecompute.ValidateLabels(fieldResourceLabels, req.Labels); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	// GCP images are created from a disk, snapshot, or import, never from a
	// source instance (that is EC2's model). Pass an empty InstanceID so the
	// driver takes the source-based path; record the source in the description
	// so a read reflects what it was built from.
	if err := h.validateImage(r.Context(), &req, rp.Project); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	cfg := computedriver.ImageConfig{
		Name:        req.Name,
		Description: imageSourceDescription(&req),
		Tags:        h.mergeImageTags(r.Context(), req.Labels, &req),
	}

	if _, err := h.compute.CreateImage(r.Context(), cfg); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	op := h.ops.RecordDone(hostFromRequest(r), rp.Project, gcprest.ScopeGlobal, "",
		"images", req.Name, "insert")

	gcprest.WriteJSON(w, http.StatusOK, op)
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) getImage(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	img, err := findImageByName(r.Context(), h.compute, rp.ResourceName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toImageResponse(img, rp, hostFromRequest(r)))
}

//nolint:gocritic,dupl // rp is a request-scoped value; list/delete shape is duplicate-by-design across resources
func (h *Handler) listImages(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	imgs, err := h.compute.DescribeImages(r.Context(), nil)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	host := hostFromRequest(r)
	out := make([]imageResponse, 0, len(imgs))

	for i := range imgs {
		scope := rp
		scope.ResourceName = tagOr(imgs[i].Tags, gcpImageNameTag, imgs[i].Name)
		out = append(out, toImageResponse(&imgs[i], scope, host))
	}

	items, next, ok := gcplist.FilterPage(w, r, out, func(x imageResponse) string { return x.Name })
	if !ok {
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, imageListResponse{
		Kind:          imageListKind,
		ID:            "projects/" + rp.Project + "/global/images",
		Items:         items,
		NextPageToken: next,
		SelfLink:      gcprest.SelfLink(host, rp.Project, gcprest.ScopeGlobal, "", "images", ""),
	})
}

//nolint:gocritic,dupl // rp is a request-scoped value; delete/setLabels shape is duplicate-by-design across resources
func (h *Handler) deleteImage(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	img, err := findImageByName(r.Context(), h.compute, rp.ResourceName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if err := h.compute.DeregisterImage(r.Context(), img.ID); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	h.dropPolicy(rp)

	op := h.ops.RecordDone(hostFromRequest(r), rp.Project, gcprest.ScopeGlobal, "",
		"images", rp.ResourceName, "delete")

	gcprest.WriteJSON(w, http.StatusOK, op)
}

// setImageLabels handles POST .../global/images/{image}/setLabels, replacing
// the image's user labels under labelFingerprint optimistic-concurrency.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) setImageLabels(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	var body setLabelsRequest
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	img, err := findImageByName(r.Context(), h.compute, rp.ResourceName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	labeler, ok := h.compute.(resourceLabelMutator)
	if !ok {
		writeNotImplemented(w, "image setLabels")
		return
	}

	h.applyResourceSetLabels(w, r, rp, body, img.Tags, resourceImages,
		func(set map[string]string, remove []string) error {
			return labeler.SetImageLabelsGCP(img.ID, set, remove)
		})
}

// imageSourceDescription records the source the image was built from so a read
// reflects it. Falls back to the image name when no source was given (import).
func imageSourceDescription(req *imageRequest) string {
	switch {
	case req.SourceDisk != "":
		return "sourceDisk: " + req.SourceDisk
	case req.SourceSnapshot != "":
		return "sourceSnapshot: " + req.SourceSnapshot
	default:
		return req.Name
	}
}

func findImageByName(ctx context.Context, c computedriver.Compute, name string) (*computedriver.ImageInfo, error) {
	imgs, err := c.DescribeImages(ctx, nil)
	if err != nil {
		return nil, err
	}

	for i := range imgs {
		if tagOr(imgs[i].Tags, gcpImageNameTag, imgs[i].Name) == name {
			return &imgs[i], nil
		}

		// Fall back to matching the driver-supplied Name field.
		if !strings.Contains(imgs[i].ID, "/") && imgs[i].Name == name {
			return &imgs[i], nil
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound, "image %s not found", name)
}

//nolint:gocritic // rp is a request-scoped value
func toImageResponse(img *computedriver.ImageInfo, rp gcprest.ResourcePath, host string) imageResponse {
	name := tagOr(img.Tags, gcpImageNameTag, img.Name)
	sourceDisk := img.Tags[gcpImageSourceDiskTag]

	return imageResponse{
		Kind:              imageKind,
		ID:                numericID(img.ID),
		Name:              name,
		Status:            diskStatusReady,
		SelfLink:          gcprest.SelfLink(host, rp.Project, gcprest.ScopeGlobal, "", "images", name),
		SourceDisk:        sourceDisk,
		SourceDiskID:      recordedSourceID(img.Tags, gcpImageSourceDiskIDTag, sourceDisk),
		SourceSnapshot:    img.Tags[gcpImageSourceSnapshotTag],
		Family:            img.Tags[gcecompute.ImageFamilyTag],
		DiskSizeGb:        img.Tags[gcpImageDiskSizeGbTag],
		Labels:            userLabels(img.Tags),
		LabelFingerprint:  labelFingerprintFor(userLabels(img.Tags)),
		CreationTimestamp: img.CreatedAt,
		Description:       img.Tags[gcpImageDescriptionTag],
		Deprecated:        gcecompute.ImageDeprecationOf(img.Tags),
	}
}

// mergeImageTags builds the image's tag map: user labels plus the internal tags
// round-tripping the GCP name and source fields (sourceDisk/sourceSnapshot/
// family/diskSizeGb). diskSizeGb is resolved from the source disk when the
// request does not carry it, mirroring real GCP.
func (h *Handler) mergeImageTags(ctx context.Context, in map[string]string, req *imageRequest) map[string]string {
	out := make(map[string]string, len(in)+internalTagCap)

	for k, v := range in {
		out[k] = v
	}

	out[gcpImageNameTag] = req.Name

	putIfSet(out, gcpImageSourceDiskTag, req.SourceDisk)
	putIfSet(out, gcpImageSourceDiskIDTag, h.sourceDiskID(ctx, projectctx.ProjectOr(ctx, ""), req.SourceDisk))
	putIfSet(out, gcpImageSourceSnapshotTag, req.SourceSnapshot)
	putIfSet(out, gcecompute.ImageFamilyTag, req.Family)
	putIfSet(out, gcpImageDescriptionTag, req.Description)

	if size := h.imageDiskSizeGb(ctx, req); size != "" {
		out[gcpImageDiskSizeGbTag] = size
	}

	return out
}

// imageDiskSizeGb returns the image's diskSizeGb as a string: the request value
// when given, otherwise the size of the source disk it is built from.
func (h *Handler) imageDiskSizeGb(ctx context.Context, req *imageRequest) string {
	if req.DiskSizeGb > 0 {
		return strconv.Itoa(int(req.DiskSizeGb))
	}

	if req.SourceSnapshot != "" {
		if size, err := h.sourceSnapshotSizeGb(ctx, "", req.SourceSnapshot); err == nil {
			return strconv.Itoa(size)
		}
	}

	if req.SourceImage != "" {
		if size, err := h.sourceImageSizeGb(ctx, projectctx.ProjectOr(ctx, ""), req.SourceImage); err == nil && size > 0 {
			return strconv.Itoa(size)
		}
	}

	if req.SourceDisk == "" {
		return ""
	}

	diskCtx, _ := refScope(ctx, projectctx.ProjectOr(ctx, ""), req.SourceDisk)

	if vol, err := findDiskByName(diskCtx, h.compute, lastSegment(req.SourceDisk), zoneFromDiskURL(req.SourceDisk)); err == nil {
		return strconv.Itoa(vol.Size)
	}

	return ""
}

// zoneFromDiskURL extracts the zone from a zonal disk self-link of the form
// ".../zones/{zone}/disks/{name}". It returns "" when no zone segment is
// present, which matches a disk in any zone (defensive for bare names).
func zoneFromDiskURL(url string) string {
	segs := strings.Split(url, "/")
	for i := 0; i+1 < len(segs); i++ {
		if segs[i] == "zones" {
			return segs[i+1]
		}
	}

	return ""
}

// putIfSet inserts key=val into m only when val is non-empty.
func putIfSet(m map[string]string, key, val string) {
	if val != "" {
		m[key] = val
	}
}
