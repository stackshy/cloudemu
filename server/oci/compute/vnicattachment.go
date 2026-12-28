package compute

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func (h *Handler) vnicAttachmentOps() crud {
	return crud{
		create: h.attachVNIC,
		list:   h.listVNICAttachments,
		get:    h.getVNICAttachment,
		remove: h.detachVNIC,
	}
}

func (h *Handler) attachVNIC(w http.ResponseWriter, r *http.Request) {
	var req vnicAttachmentRequest

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	if req.InstanceID == "" || req.CreateVnicDetails == nil || req.CreateVnicDetails.SubnetID == "" {
		ocirest.WriteDriverError(w, r, cerrors.New(cerrors.InvalidArgument, "instanceId and createVnicDetails.subnetId are required"))

		return
	}

	vnic := req.CreateVnicDetails
	displayName := firstNonEmpty(req.DisplayName, vnic.DisplayName)

	att, err := h.extras.AttachVNIC(r.Context(), req.InstanceID, vnic.SubnetID,
		displayName, vnic.HostnameLabel, vnic.NsgIDs)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.AcceptWorkRequest(w, r)
	ocirest.WriteJSON(w, r, http.StatusOK, h.toVNICAttachmentResponse(att))
}

func (h *Handler) listVNICAttachments(w http.ResponseWriter, r *http.Request) {
	compartmentID, given := ocirest.RequireCompartmentID(w, r)
	if !given {
		return
	}

	q := r.URL.Query()

	atts, err := h.extras.ListVNICAttachments(r.Context(), compartmentID, q.Get("instanceId"), q.Get("vnicId"))
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	renderPage(w, r, atts, h.toVNICAttachmentResponse)
}

func (h *Handler) getVNICAttachment(w http.ResponseWriter, r *http.Request, id string) {
	att, err := h.extras.GetVNICAttachment(r.Context(), id)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, h.toVNICAttachmentResponse(att))
}

func (h *Handler) detachVNIC(w http.ResponseWriter, r *http.Request, id string) {
	ctx := scope.WithCompartment(r.Context(), h.compartmentOf(id))

	if err := h.extras.DetachVNIC(ctx, id); err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.AcceptWorkRequest(w, r)
	ocirest.WriteJSON(w, r, http.StatusNoContent, nil)
}

func (h *Handler) toVNICAttachmentResponse(a *computedriver.OCIVNICAttachment) vnicAttachmentResponse {
	return vnicAttachmentResponse{
		ID:                 a.ID,
		CompartmentID:      h.compartmentOf(a.ID),
		AvailabilityDomain: a.AvailabilityDomain,
		InstanceID:         a.InstanceID,
		VnicID:             a.VNICID,
		SubnetID:           a.SubnetID,
		DisplayName:        a.DisplayName,
		NicIndex:           a.NICIndex,
		LifecycleState:     a.LifecycleState,
		TimeCreated:        a.TimeCreated,
	}
}
