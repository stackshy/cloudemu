package vcn

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// assignedEntityPrivateIP is the only entity kind a public IP can be assigned
// to in OCI.
const assignedEntityPrivateIP = "PRIVATE_IP"

// Public IP scopes. A reserved address is drawn from a regional pool and
// survives reassignment; an ephemeral one lives and dies with the private IP
// it is attached to, so its scope is that IP's availability domain.
const (
	publicIPScopeRegion = "REGION"
	publicIPScopeAD     = "AVAILABILITY_DOMAIN"
)

// Public IPs.

func (h *Handler) publicIPOps() crud {
	return crud{
		create: h.createPublicIP,
		list:   h.listPublicIPs,
		get:    h.getPublicIP,
		update: h.updatePublicIP,
		remove: h.deletePublicIP,
	}
}

func (h *Handler) createPublicIP(w http.ResponseWriter, r *http.Request) {
	var req publicIPRequest

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	info, err := h.extras.CreatePublicIP(r.Context(), netdriver.OCIPublicIPSpec{
		CompartmentID: req.CompartmentID,
		Lifetime:      req.Lifetime,
		PrivateIPID:   derefString(req.PrivateIPID),
		Tags:          withInternal(req.FreeformTags, tagDisplayName, req.DisplayName),
	})
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, h.toPublicIPResponse(info))
}

func (h *Handler) listPublicIPs(w http.ResponseWriter, r *http.Request) {
	compartmentID, given := ocirest.RequireCompartmentID(w, r)
	if !given {
		return
	}

	infos, err := h.net.DescribeAddresses(r.Context(), nil)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	lifetime := r.URL.Query().Get("lifetime")
	out := make([]publicIPResponse, 0, len(infos))

	for i := range infos {
		if !h.inCompartment(infos[i].AllocationID, compartmentID) {
			continue
		}

		if lifetime != "" && infos[i].AllocationMethod != lifetime {
			continue
		}

		out = append(out, h.toPublicIPResponse(&infos[i]))
	}

	page, ok := paginate(w, r, out)
	if !ok {
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, page)
}

func (h *Handler) getPublicIP(w http.ResponseWriter, r *http.Request, id string) {
	info, err := h.extras.GetPublicIP(r.Context(), id)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, h.toPublicIPResponse(info))
}

// updatePublicIP assigns or unassigns the address, which is what OCI's
// UpdatePublicIp does with privateIpId.
func (h *Handler) updatePublicIP(w http.ResponseWriter, r *http.Request, id string) {
	info, err := h.extras.GetPublicIP(r.Context(), id)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	var req publicIPRequest

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	// An omitted privateIpId leaves the assignment alone; an empty one asks
	// for the address to be unassigned.
	if req.PrivateIPID != nil {
		if err := h.extras.AssignPublicIP(r.Context(), id, *req.PrivateIPID); err != nil {
			ocirest.WriteDriverError(w, r, err)
			return
		}

		info.AssociationID = *req.PrivateIPID
	}

	tags := updatedTags(info.Tags, req.FreeformTags, tagDisplayName, req.DisplayName)

	if err := h.extras.SetTags(id, tags); err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	info.Tags = tags

	ocirest.WriteJSON(w, r, http.StatusOK, h.toPublicIPResponse(info))
}

func (h *Handler) deletePublicIP(w http.ResponseWriter, r *http.Request, id string) {
	if err := h.extras.DeletePublicIP(r.Context(), id); err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusNoContent, nil)
}

func (h *Handler) toPublicIPResponse(info *netdriver.ElasticIP) publicIPResponse {
	out := publicIPResponse{
		ID:             info.AllocationID,
		CompartmentID:  h.compartmentOf(info.AllocationID),
		IPAddress:      info.PublicIP,
		DisplayName:    tagOr(info.Tags, tagDisplayName, ""),
		Lifetime:       info.AllocationMethod,
		Scope:          publicIPScope(info.AllocationMethod),
		LifecycleState: lifecycleAvailable,
		TimeCreated:    h.extras.Created(info.AllocationID),
		FreeformTags:   freeformOf(info.Tags),
		DefinedTags:    definedTags{},
	}

	if info.AssociationID != "" {
		out.AssignedEntityID = info.AssociationID
		out.AssignedEntityType = assignedEntityPrivateIP
		out.PrivateIPID = info.AssociationID
	}

	return out
}

// publicIPScope reports the scope an address of the given lifetime lives at.
func publicIPScope(lifetime string) string {
	if lifetime == netdriver.OCILifetimeEphemeral {
		return publicIPScopeAD
	}

	return publicIPScopeRegion
}
