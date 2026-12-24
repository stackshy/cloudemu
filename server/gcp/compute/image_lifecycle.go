package compute

import (
	"context"
	"net/http"
	"strings"

	gcecompute "github.com/stackshy/cloudemu/v2/providers/gcp/compute"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// gcpImageDescriptionTag round-trips an image's description.
const gcpImageDescriptionTag = "cloudemu:gcpImageDescription"

// imageDeprecator is the GCE Mock's images.deprecate capability.
type imageDeprecator interface {
	DeprecateImageGCP(imageID string, d *gcecompute.ImageDeprecation) error
}

// validateImage checks an images.insert body: it needs a source, and a source
// in the caller's project must exist.
func (h *Handler) validateImage(ctx context.Context, req *imageRequest, project string) error {
	if err := gcecompute.ValidateResourceName(req.Name); err != nil {
		return err
	}

	if req.SourceDisk == "" && req.SourceSnapshot == "" && req.SourceImage == "" && req.RawDisk == nil {
		return requiredField("resource.sourceDisk")
	}

	if req.SourceDisk != "" {
		diskCtx, owner := refScope(ctx, project, req.SourceDisk)
		name, zone := lastSegment(req.SourceDisk), zoneFromDiskURL(req.SourceDisk)

		if _, err := findDiskByName(diskCtx, h.compute, name, zone); err != nil {
			return resourceNotFound("projects/" + owner + "/zones/" + zone + "/disks/" + name)
		}
	}

	if req.SourceSnapshot != "" {
		if _, err := h.sourceSnapshotSizeGb(ctx, project, req.SourceSnapshot); err != nil {
			return err
		}
	}

	_, err := h.sourceImageSizeGb(ctx, project, req.SourceImage)

	return err
}

// deprecateImage handles POST .../global/images/{image}/deprecate.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) deprecateImage(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	var body gcecompute.ImageDeprecation
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	img, err := findImageByName(r.Context(), h.compute, rp.ResourceName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	deprecator, ok := h.compute.(imageDeprecator)
	if !ok {
		writeNotImplemented(w, "image deprecate")
		return
	}

	if err := deprecator.DeprecateImageGCP(img.ID, &body); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, h.ops.RecordDoneTarget(hostFromRequest(r), rp.Project, gcprest.ScopeGlobal, "",
		resourceImages, rp.ResourceName, numericID(img.ID), "deprecate"))
}

// patchImage handles PATCH .../global/images/{image}: description, family and
// labels are the mutable fields.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) patchImage(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	var body struct {
		Description      *string           `json:"description"`
		Family           *string           `json:"family"`
		Labels           map[string]string `json:"labels"`
		LabelFingerprint string            `json:"labelFingerprint"`
	}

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
		writeNotImplemented(w, "image patch")
		return
	}

	if err := gcecompute.ValidateLabels(fieldResourceLabels, body.Labels); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if !fingerprintMatches(body.LabelFingerprint, labelFingerprintFor(userLabels(img.Tags))) {
		writeConditionNotMet(w, "labelFingerprint")
		return
	}

	set, remove := imagePatchTags(img, body.Description, body.Family, body.Labels)

	if err := labeler.SetImageLabelsGCP(img.ID, set, remove); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, h.ops.RecordDoneTarget(hostFromRequest(r), rp.Project, gcprest.ScopeGlobal, "",
		resourceImages, rp.ResourceName, numericID(img.ID), "patch"))
}

func imagePatchTags(
	img *computedriver.ImageInfo, description, family *string, labels map[string]string,
) (set map[string]string, remove []string) {
	set = map[string]string{}

	for tag, value := range map[string]*string{gcpImageDescriptionTag: description, gcecompute.ImageFamilyTag: family} {
		switch {
		case value == nil:
		case strings.TrimSpace(*value) == "":
			remove = append(remove, tag)
		default:
			set[tag] = *value
		}
	}

	if labels == nil {
		return set, remove
	}

	for k := range userLabels(img.Tags) {
		if _, keep := labels[k]; !keep {
			remove = append(remove, k)
		}
	}

	for k, v := range labels {
		set[k] = v
	}

	return set, remove
}
