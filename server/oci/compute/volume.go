package compute

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// volumeTypeBlock is the portable volume type OCI's block volumes report.
const volumeTypeBlock = "block"

func (h *Handler) volumeOps() crud {
	return crud{
		create: h.createVolume,
		list:   h.listVolumes,
		get:    h.getVolume,
		update: h.updateVolume,
		remove: h.deleteVolume,
	}
}

func (h *Handler) createVolume(w http.ResponseWriter, r *http.Request) {
	var req volumeRequest

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	size := req.SizeInGBs
	if size == 0 && req.SizeInMBs != 0 {
		size = req.SizeInMBs / 1024
	}

	cfg := computedriver.VolumeConfig{
		Size:             size,
		VolumeType:       volumeTypeBlock,
		AvailabilityZone: req.AvailabilityDomain,
		Tags:             withInternal(req.FreeformTags, tagDisplayName, req.DisplayName),
		IOPS:             req.VpusPerGB,
	}

	ctx := scope.WithNamedCompartment(r.Context(), req.CompartmentID)
	info, err := h.extras.CreateVolumeFrom(ctx, cfg, toSourceDetails(req.SourceDetails))
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.AcceptWorkRequest(w, r)
	ocirest.WriteJSON(w, r, http.StatusOK, h.toVolumeResponse(info))
}

func (h *Handler) listVolumes(w http.ResponseWriter, r *http.Request) {
	compartmentID, given := ocirest.RequireCompartmentID(w, r)
	if !given {
		return
	}

	infos, err := h.compute.DescribeVolumes(r.Context(), nil)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	scopedList(h, w, r, compartmentID, infos,
		func(v *computedriver.VolumeInfo) string { return v.ID },
		h.toVolumeResponse)
}

func (h *Handler) getVolume(w http.ResponseWriter, r *http.Request, id string) {
	info, err := h.extras.GetOCIVolume(r.Context(), id)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, h.toVolumeResponse(info))
}

func (h *Handler) updateVolume(w http.ResponseWriter, r *http.Request, id string) {
	var req volumeRequest

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	info, err := h.extras.UpdateBlockVolume(r.Context(), id,
		displayNameUpdate(req.DisplayName, req.FreeformTags), req.SizeInGBs, req.VpusPerGB)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, h.toVolumeResponse(info))
}

func (h *Handler) deleteVolume(w http.ResponseWriter, r *http.Request, id string) {
	ctx := scope.WithCompartment(r.Context(), h.compartmentOf(id))

	if err := h.compute.DeleteVolume(ctx, id); err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.AcceptWorkRequest(w, r)
	ocirest.WriteJSON(w, r, http.StatusNoContent, nil)
}

func (h *Handler) toVolumeResponse(info *computedriver.VolumeInfo) volumeResponse {
	source, vpus := h.extras.VolumeSource(info.ID)

	return volumeResponse{
		ID:                 info.ID,
		CompartmentID:      h.compartmentOf(info.ID),
		AvailabilityDomain: info.AvailabilityZone,
		DisplayName:        tagOr(info.Tags, tagDisplayName, ""),
		SizeInGBs:          info.Size,
		SizeInMBs:          gbsToMBs(info.Size),
		VpusPerGB:          vpus,
		SourceDetails:      toVolumeSourceWire(source),
		IsHydrated:         true,
		LifecycleState:     storageLifecycle(info.State),
		TimeCreated:        info.CreatedAt,
		FreeformTags:       freeformOf(info.Tags),
		DefinedTags:        definedTags{},
	}
}

func (h *Handler) volumeAttachmentOps() crud {
	return crud{
		create: h.attachVolume,
		list:   h.listVolumeAttachments,
		get:    h.getVolumeAttachment,
		remove: h.detachVolume,
	}
}

func (h *Handler) attachVolume(w http.ResponseWriter, r *http.Request) {
	var req volumeAttachmentRequest

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	att, err := h.extras.AttachVolumeToInstance(r.Context(), computedriver.OCIVolumeAttachment{
		InstanceID:                     req.InstanceID,
		VolumeID:                       req.VolumeID,
		DisplayName:                    req.DisplayName,
		Device:                         req.Device,
		AttachmentType:                 req.Type,
		IsReadOnly:                     req.IsReadOnly,
		IsShareable:                    req.IsShareable,
		IsPVEncryptionInTransitEnabled: req.IsPvEncryptionInTransitEnabled,
	})
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.AcceptWorkRequest(w, r)
	ocirest.WriteJSON(w, r, http.StatusOK, h.toVolumeAttachmentResponse(att))
}

func (h *Handler) listVolumeAttachments(w http.ResponseWriter, r *http.Request) {
	compartmentID, given := ocirest.RequireCompartmentID(w, r)
	if !given {
		return
	}

	q := r.URL.Query()

	atts, err := h.extras.ListVolumeAttachments(r.Context(), compartmentID, q.Get("instanceId"), q.Get("volumeId"))
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	renderPage(w, r, atts, h.toVolumeAttachmentResponse)
}

func (h *Handler) getVolumeAttachment(w http.ResponseWriter, r *http.Request, id string) {
	att, err := h.extras.GetVolumeAttachment(r.Context(), id)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, h.toVolumeAttachmentResponse(att))
}

func (h *Handler) detachVolume(w http.ResponseWriter, r *http.Request, id string) {
	ctx := scope.WithCompartment(r.Context(), h.compartmentOf(id))

	if err := h.extras.DetachVolumeAttachment(ctx, id); err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.AcceptWorkRequest(w, r)
	ocirest.WriteJSON(w, r, http.StatusNoContent, nil)
}

func (h *Handler) toVolumeAttachmentResponse(a *computedriver.OCIVolumeAttachment) volumeAttachmentResponse {
	return volumeAttachmentResponse{
		ID:                             a.ID,
		CompartmentID:                  h.compartmentOf(a.ID),
		AttachmentType:                 a.AttachmentType,
		AvailabilityDomain:             a.AvailabilityDomain,
		InstanceID:                     a.InstanceID,
		VolumeID:                       a.VolumeID,
		DisplayName:                    a.DisplayName,
		Device:                         a.Device,
		IsReadOnly:                     a.IsReadOnly,
		IsShareable:                    a.IsShareable,
		IsPvEncryptionInTransitEnabled: a.IsPVEncryptionInTransitEnabled,
		LifecycleState:                 a.LifecycleState,
		TimeCreated:                    a.TimeCreated,
		Ipv4:                           a.IPv4,
		Iqn:                            a.IQN,
		Port:                           a.Port,
	}
}
