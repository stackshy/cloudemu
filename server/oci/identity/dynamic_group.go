package identity

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// routeDynamicGroup dispatches the /dynamicGroups surface.
func (h *Handler) routeDynamicGroup(w http.ResponseWriter, r *http.Request, id string) {
	if h.dynamicGroups == nil {
		capabilityMissing(w, r, kindDynamicGroup)
		return
	}

	ops := collectionOps{
		kind:   kindDynamicGroup,
		create: h.createDynamicGroup,
		list:   h.listDynamicGroups,
		get:    h.getDynamicGroup,
		update: h.updateDynamicGroup,
		remove: h.deleteDynamicGroup,
	}

	ops.route(w, r, id)
}

func (h *Handler) createDynamicGroup(w http.ResponseWriter, r *http.Request) {
	var body createDynamicGroupBody
	if !ocirest.DecodeJSON(w, r, &body) {
		return
	}

	if !requireBodyCompartment(w, r, body.CompartmentID) {
		return
	}

	if strings.TrimSpace(body.MatchingRule) == "" {
		ocirest.WriteDriverError(w, r, cerrors.New(cerrors.InvalidArgument, "matchingRule is required"))
		return
	}

	info, err := h.dynamicGroups.CreateOCIDynamicGroup(r.Context(), iamdriver.OCIDynamicGroupSpec{
		CompartmentID: body.CompartmentID,
		Name:          body.Name,
		Description:   body.Description,
		MatchingRule:  body.MatchingRule,
		FreeformTags:  body.FreeformTags,
	})
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, toDynamicGroupResource(info))
}

func (h *Handler) listDynamicGroups(w http.ResponseWriter, r *http.Request) {
	compartmentID, given := ocirest.RequireCompartmentID(w, r)
	if !given {
		return
	}

	infos, err := h.dynamicGroups.ListOCIDynamicGroups(r.Context(), compartmentID)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	writeNamedList(w, r, infos, func(dg *iamdriver.OCIDynamicGroupInfo) string { return dg.Name },
		toDynamicGroupResource)
}

func (h *Handler) getDynamicGroup(w http.ResponseWriter, r *http.Request, id string) {
	info, err := h.dynamicGroups.GetOCIDynamicGroup(r.Context(), id)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, toDynamicGroupResource(info))
}

func (h *Handler) updateDynamicGroup(w http.ResponseWriter, r *http.Request, id string) {
	var body updateDynamicGroupBody
	if !ocirest.DecodeJSON(w, r, &body) {
		return
	}

	info, err := h.dynamicGroups.UpdateOCIDynamicGroup(r.Context(), id, body.dynamicGroupUpdate())
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, toDynamicGroupResource(info))
}

func (h *Handler) deleteDynamicGroup(w http.ResponseWriter, r *http.Request, id string) {
	if err := h.dynamicGroups.DeleteOCIDynamicGroup(r.Context(), id); err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusNoContent, nil)
}
