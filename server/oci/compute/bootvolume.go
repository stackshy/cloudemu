package compute

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func (h *Handler) bootVolumeOps() crud {
	return crud{
		create: h.createBootVolume,
		list:   h.listBootVolumes,
		get:    h.getBootVolume,
		update: h.updateBootVolume,
		remove: h.deleteBootVolume,
	}
}

func (h *Handler) createBootVolume(w http.ResponseWriter, r *http.Request) {
	var req bootVolumeRequest

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	if req.CompartmentID == "" {
		ocirest.WriteDriverError(w, r, cerrors.New(cerrors.InvalidArgument, "compartmentId is required"))
		return
	}

	if !h.requireCompartment(w, r, req.CompartmentID) {
		return
	}

	source := toSourceDetails(req.SourceDetails)
	if source.SourceType == "" {
		ocirest.WriteDriverError(w, r, cerrors.New(cerrors.InvalidArgument,
			"sourceDetails is required: a boot volume is cloned from one or restored from a backup"))

		return
	}

	ctx := scope.WithCompartment(r.Context(), req.CompartmentID)
	bv, err := h.extras.CreateBootVolume(ctx, computedriver.OCIBootVolume{
		AvailabilityDomain: req.AvailabilityDomain,
		DisplayName:        req.DisplayName,
		SizeInGBs:          req.SizeInGBs,
		VpusPerGB:          req.VpusPerGB,
		SourceDetails:      source,
		Tags:               freeformOf(req.FreeformTags),
	})
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.AcceptWorkRequest(w, r)
	ocirest.WriteJSON(w, r, http.StatusOK, h.toBootVolumeResponse(bv))
}

func (h *Handler) listBootVolumes(w http.ResponseWriter, r *http.Request) {
	compartmentID, given := ocirest.RequireCompartmentID(w, r)
	if !given {
		return
	}

	vols, err := h.extras.ListBootVolumes(r.Context(), compartmentID)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	renderPage(w, r, vols, h.toBootVolumeResponse)
}

func (h *Handler) getBootVolume(w http.ResponseWriter, r *http.Request, id string) {
	bv, err := h.extras.GetBootVolume(r.Context(), id)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, h.toBootVolumeResponse(bv))
}

func (h *Handler) updateBootVolume(w http.ResponseWriter, r *http.Request, id string) {
	var req bootVolumeRequest

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	bv, err := h.extras.UpdateBootVolume(r.Context(), id,
		displayNameUpdate(req.DisplayName, req.FreeformTags), req.SizeInGBs, req.VpusPerGB)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, h.toBootVolumeResponse(bv))
}

func (h *Handler) deleteBootVolume(w http.ResponseWriter, r *http.Request, id string) {
	ctx := scope.WithCompartment(r.Context(), h.compartmentOf(id))

	if err := h.extras.DeleteBootVolume(ctx, id); err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.AcceptWorkRequest(w, r)
	ocirest.WriteJSON(w, r, http.StatusNoContent, nil)
}

func (h *Handler) toBootVolumeResponse(bv *computedriver.OCIBootVolume) bootVolumeResponse {
	return bootVolumeResponse{
		ID:                 bv.ID,
		CompartmentID:      h.compartmentOf(bv.ID),
		AvailabilityDomain: bv.AvailabilityDomain,
		DisplayName:        bv.DisplayName,
		SizeInGBs:          bv.SizeInGBs,
		VpusPerGB:          bv.VpusPerGB,
		ImageID:            bv.ImageID,
		SourceDetails:      toVolumeSourceWire(bv.SourceDetails),
		VolumeGroupID:      bv.VolumeGroupID,
		IsHydrated:         bv.IsHydrated,
		LifecycleState:     bv.LifecycleState,
		TimeCreated:        bv.TimeCreated,
		FreeformTags:       freeformOf(bv.Tags),
		DefinedTags:        definedTags{},
	}
}

func (h *Handler) bootVolumeAttachmentOps() crud {
	return crud{
		create: h.attachBootVolume,
		list:   h.listBootVolumeAttachments,
		get:    h.getBootVolumeAttachment,
		remove: h.detachBootVolume,
	}
}

func (h *Handler) attachBootVolume(w http.ResponseWriter, r *http.Request) {
	var req bootVolumeAttachmentRequest

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	if req.InstanceID == "" || req.BootVolumeID == "" {
		ocirest.WriteDriverError(w, r, cerrors.New(cerrors.InvalidArgument, "instanceId and bootVolumeId are required"))

		return
	}

	att, err := h.extras.AttachBootVolume(r.Context(), req.InstanceID, req.BootVolumeID, req.DisplayName)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.AcceptWorkRequest(w, r)
	ocirest.WriteJSON(w, r, http.StatusOK, h.toBootVolumeAttachmentResponse(att))
}

func (h *Handler) listBootVolumeAttachments(w http.ResponseWriter, r *http.Request) {
	compartmentID, given := ocirest.RequireCompartmentID(w, r)
	if !given {
		return
	}

	q := r.URL.Query()

	atts, err := h.extras.ListBootVolumeAttachments(r.Context(), compartmentID,
		q.Get("instanceId"), q.Get("bootVolumeId"))
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	renderPage(w, r, atts, h.toBootVolumeAttachmentResponse)
}

func (h *Handler) getBootVolumeAttachment(w http.ResponseWriter, r *http.Request, id string) {
	att, err := h.extras.GetBootVolumeAttachment(r.Context(), id)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, h.toBootVolumeAttachmentResponse(att))
}

func (h *Handler) detachBootVolume(w http.ResponseWriter, r *http.Request, id string) {
	ctx := scope.WithCompartment(r.Context(), h.compartmentOf(id))

	if err := h.extras.DetachBootVolume(ctx, id); err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.AcceptWorkRequest(w, r)
	ocirest.WriteJSON(w, r, http.StatusNoContent, nil)
}

func (h *Handler) toBootVolumeAttachmentResponse(a *computedriver.OCIBootVolumeAttachment) bootVolumeAttachmentResponse {
	return bootVolumeAttachmentResponse{
		ID:                 a.ID,
		CompartmentID:      h.compartmentOf(a.ID),
		AvailabilityDomain: a.AvailabilityDomain,
		InstanceID:         a.InstanceID,
		BootVolumeID:       a.BootVolumeID,
		DisplayName:        a.DisplayName,
		LifecycleState:     a.LifecycleState,
		TimeCreated:        a.TimeCreated,
	}
}
