package compute

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// gcpImageDescriptionTag round-trips an image's description.
const gcpImageDescriptionTag = computedriver.GCPImageDescriptionTag

// deprecateImage handles POST .../global/images/{image}/deprecate.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) deprecateImage(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	var body computedriver.GCPImageDeprecation
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	img, err := h.gce.FindImageGCP(r.Context(), rp.ResourceName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	deprecator, ok := h.compute.(computedriver.GCPImages)
	if !ok {
		writeNotImplemented(w, "image deprecate")
		return
	}

	if err := deprecator.DeprecateImageGCP(r.Context(), img.ID, &body); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteComputeOperation(w, r, hostFromRequest(r))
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

	img, err := h.gce.FindImageGCP(r.Context(), rp.ResourceName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	labeler, ok := h.compute.(computedriver.GCPResourceLabels)
	if !ok {
		writeNotImplemented(w, "image patch")
		return
	}

	if !fingerprintMatches(body.LabelFingerprint, labelFingerprintFor(userLabels(img.Tags))) {
		writeConditionNotMet(w, "labelFingerprint")
		return
	}

	patch := &computedriver.GCPImagePatch{Description: body.Description, Family: body.Family, Labels: body.Labels}

	if body.Labels != nil {
		for k := range userLabels(img.Tags) {
			if _, keep := body.Labels[k]; !keep {
				patch.Remove = append(patch.Remove, k)
			}
		}
	}

	if err := labeler.PatchImageGCP(r.Context(), img.ID, patch); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteComputeOperation(w, r, hostFromRequest(r))
}
