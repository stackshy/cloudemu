package compute

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcplist"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// gcpImageNameTag is the tag we round-trip the image name through.
const gcpImageNameTag = computedriver.GCPImageNameTag

// Internal tags round-tripping the GCP-specific image fields the portable
// compute driver model does not carry, so a read reflects them.
const (
	// imageSourceType is the only sourceType Compute Engine images have.
	imageSourceType           = "RAW"
	gcpImageSourceDiskTag     = computedriver.GCPImageSourceDiskTag
	gcpImageSourceSnapshotTag = computedriver.GCPImageSourceSnapshotTag
	gcpImageDiskSizeGbTag     = computedriver.GCPImageDiskSizeGbTag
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
	Kind              string                             `json:"kind"`
	ID                string                             `json:"id"`
	Name              string                             `json:"name"`
	Status            string                             `json:"status"`
	SelfLink          string                             `json:"selfLink"`
	SourceDisk        string                             `json:"sourceDisk,omitempty"`
	SourceDiskID      string                             `json:"sourceDiskId,omitempty"`
	SourceType        string                             `json:"sourceType,omitempty"`
	Architecture      string                             `json:"architecture,omitempty"`
	SourceSnapshot    string                             `json:"sourceSnapshot,omitempty"`
	Family            string                             `json:"family,omitempty"`
	DiskSizeGb        string                             `json:"diskSizeGb,omitempty"`
	Labels            map[string]string                  `json:"labels,omitempty"`
	LabelFingerprint  string                             `json:"labelFingerprint,omitempty"`
	CreationTimestamp string                             `json:"creationTimestamp,omitempty"`
	Description       string                             `json:"description,omitempty"`
	Deprecated        *computedriver.GCPImageDeprecation `json:"deprecated,omitempty"`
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
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "images are global resources"))
		return
	}

	var req imageRequest

	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	cfg, err := h.gce.NewImageGCP(r.Context(), &computedriver.GCPNewImage{
		Name: req.Name, SourceDisk: req.SourceDisk, SourceSnapshot: req.SourceSnapshot, SourceImage: req.SourceImage,
		RawDisk: req.RawDisk != nil, Family: req.Family, Description: req.Description, DiskSizeGb: int(req.DiskSizeGb), Labels: req.Labels,
	})
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if _, err := h.compute.CreateImage(r.Context(), *cfg); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteComputeOperation(w, r, hostFromRequest(r))
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) getImage(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	img, err := h.gce.FindImageGCP(r.Context(), rp.ResourceName)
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
	img, err := h.gce.FindImageGCP(r.Context(), rp.ResourceName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if err := h.compute.DeregisterImage(r.Context(), img.ID); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	h.dropPolicy(r.Context(), rp)

	gcprest.WriteComputeOperation(w, r, hostFromRequest(r))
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

	img, err := h.gce.FindImageGCP(r.Context(), rp.ResourceName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	labeler, ok := h.compute.(computedriver.GCPResourceLabels)
	if !ok {
		writeNotImplemented(w, "image setLabels")
		return
	}

	h.applyResourceSetLabels(w, r, body, img.Tags,
		func(set map[string]string, remove []string) error {
			return labeler.SetImageLabelsGCP(r.Context(), img.ID, set, remove)
		})
}

//nolint:gocritic // rp is a request-scoped value
func toImageResponse(img *computedriver.ImageInfo, rp gcprest.ResourcePath, host string) imageResponse {
	name := tagOr(img.Tags, gcpImageNameTag, img.Name)
	sourceDisk := img.Tags[gcpImageSourceDiskTag]

	resp := imageResponse{
		Kind:              imageKind,
		ID:                numericID(img.ID),
		Name:              name,
		Status:            diskStatusReady,
		SelfLink:          gcprest.SelfLink(host, rp.Project, gcprest.ScopeGlobal, "", "images", name),
		SourceDisk:        sourceDisk,
		SourceSnapshot:    img.Tags[gcpImageSourceSnapshotTag],
		Family:            img.Tags[computedriver.GCPImageFamilyTag],
		DiskSizeGb:        img.Tags[gcpImageDiskSizeGbTag],
		SourceType:        imageSourceType,
		Labels:            userLabels(img.Tags),
		LabelFingerprint:  labelFingerprintFor(userLabels(img.Tags)),
		CreationTimestamp: img.CreatedAt,
		Description:       img.Tags[gcpImageDescriptionTag],
		Deprecated:        computedriver.GCPImageDeprecationOf(img.Tags),
	}

	if sourceDisk != "" {
		resp.SourceDiskID = sourceID(img.SourceDiskID, sourceDisk)
	}

	return resp
}
