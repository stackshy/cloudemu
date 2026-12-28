package identity

import (
	"net/http"
	"strconv"

	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// routeCompartment dispatches the /compartments surface.
func (h *Handler) routeCompartment(w http.ResponseWriter, r *http.Request, id string) {
	if h.compartments == nil {
		capabilityMissing(w, r, kindCompartment)
		return
	}

	ops := collectionOps{
		kind:   kindCompartment,
		create: h.createCompartment,
		list:   h.listCompartments,
		get:    h.getCompartment,
		update: h.updateCompartment,
		remove: h.deleteCompartment,
	}

	ops.route(w, r, id)
}

func (h *Handler) createCompartment(w http.ResponseWriter, r *http.Request) {
	var body createCompartmentBody
	if !ocirest.DecodeJSON(w, r, &body) {
		return
	}

	info, err := h.compartments.CreateCompartment(r.Context(), iamdriver.OCICompartmentSpec{
		ParentID:     body.CompartmentID,
		Name:         body.Name,
		Description:  body.Description,
		FreeformTags: body.FreeformTags,
		DefinedTags:  body.DefinedTags,
	})
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.AcceptWorkRequest(w, r)
	ocirest.WriteJSON(w, r, http.StatusOK, toCompartmentResource(info))
}

// listCompartments lists the children of the compartment named by
// compartmentId, descending the tree only when compartmentIdInSubtree is set.
// That is the one place OCI resolves ancestry rather than matching exactly.
func (h *Handler) listCompartments(w http.ResponseWriter, r *http.Request) {
	parentID, given := ocirest.RequireCompartmentID(w, r)
	if !given {
		return
	}

	query := r.URL.Query()
	inSubtree, _ := strconv.ParseBool(query.Get("compartmentIdInSubtree"))

	infos, err := h.compartments.FindCompartments(r.Context(), iamdriver.OCICompartmentFilter{
		ParentID:       parentID,
		InSubtree:      inSubtree,
		Name:           query.Get("name"),
		LifecycleState: query.Get("lifecycleState"),
	})
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	out := make([]compartmentResource, 0, len(infos))
	for i := range infos {
		out = append(out, toCompartmentResource(&infos[i]))
	}

	writeList(w, r, out)
}

func (h *Handler) getCompartment(w http.ResponseWriter, r *http.Request, id string) {
	info, err := h.compartments.GetCompartment(r.Context(), id)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, toCompartmentResource(info))
}

func (h *Handler) updateCompartment(w http.ResponseWriter, r *http.Request, id string) {
	var body updateBody
	if !ocirest.DecodeJSON(w, r, &body) {
		return
	}

	info, err := h.compartments.UpdateCompartment(r.Context(), id, body.identityUpdate())
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, toCompartmentResource(info))
}

func (h *Handler) deleteCompartment(w http.ResponseWriter, r *http.Request, id string) {
	if _, err := h.compartments.DeleteCompartment(r.Context(), id); err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.AcceptWorkRequest(w, r)
	ocirest.WriteJSON(w, r, http.StatusAccepted, nil)
}
