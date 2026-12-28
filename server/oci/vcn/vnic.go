package vcn

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// VNICs. OCI creates them through Compute's VNIC attachments, so the
// networking surface only reads and updates them.

func (h *Handler) serveVNIC(w http.ResponseWriter, r *http.Request, rt route) {
	if rt.ID == "" {
		methodNotAllowed(w, r)
		return
	}

	switch r.Method {
	case http.MethodGet:
		h.getVNIC(w, r, rt.ID)
	case http.MethodPut:
		h.updateVNIC(w, r, rt.ID)
	default:
		methodNotAllowed(w, r)
	}
}

func (h *Handler) getVNIC(w http.ResponseWriter, r *http.Request, id string) {
	vnic, err := h.extras.GetVNIC(r.Context(), id)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, h.toVNICResponse(vnic))
}

func (h *Handler) updateVNIC(w http.ResponseWriter, r *http.Request, id string) {
	var req vnicRequest

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	vnic, err := h.extras.UpdateVNIC(r.Context(), id, req.DisplayName, req.HostnameLabel, req.NSGIDs)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, h.toVNICResponse(vnic))
}

func (h *Handler) toVNICResponse(v *netdriver.OCIVNIC) vnicResponse {
	nsgIDs := v.NSGIDs
	if nsgIDs == nil {
		nsgIDs = []string{}
	}

	return vnicResponse{
		ID:             v.ID,
		CompartmentID:  h.compartmentOf(v.ID),
		SubnetID:       v.SubnetID,
		DisplayName:    v.Name,
		HostnameLabel:  v.Hostname,
		PrivateIP:      v.PrivateIP,
		PublicIP:       v.PublicIP,
		MacAddress:     v.MacAddress,
		IsPrimary:      v.IsPrimary,
		NSGIDs:         nsgIDs,
		LifecycleState: v.State,
		TimeCreated:    h.extras.Created(v.ID),
	}
}

// Private IPs.

func (h *Handler) privateIPOps() crud {
	return crud{
		create: h.createPrivateIP,
		list:   h.listPrivateIPs,
		get:    h.getPrivateIP,
		update: h.updatePrivateIP,
		remove: h.deletePrivateIP,
	}
}

func (h *Handler) createPrivateIP(w http.ResponseWriter, r *http.Request) {
	var req privateIPRequest

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	info, err := h.extras.CreatePrivateIP(r.Context(), req.VNICID, req.IPAddress,
		derefString(req.DisplayName), derefString(req.HostnameLabel))
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, h.toPrivateIPResponse(info))
}

// listPrivateIPs answers OCI's ListPrivateIps, which filters by VNIC or
// subnet rather than by compartment: the address belongs to whatever
// compartment its subnet does, so one of the two is required and the results
// never span compartments.
func (h *Handler) listPrivateIPs(w http.ResponseWriter, r *http.Request) {
	infos, err := h.extras.FindPrivateIPs(r.Context(), netdriver.OCIPrivateIPFilter{
		VNICID:   r.URL.Query().Get("vnicId"),
		SubnetID: r.URL.Query().Get("subnetId"),
		Address:  r.URL.Query().Get("ipAddress"),
	})
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	out := make([]privateIPResponse, 0, len(infos))
	for i := range infos {
		out = append(out, h.toPrivateIPResponse(&infos[i]))
	}

	page, ok := paginate(w, r, out)
	if !ok {
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, page)
}

func (h *Handler) getPrivateIP(w http.ResponseWriter, r *http.Request, id string) {
	info, err := h.extras.GetPrivateIP(r.Context(), id)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, h.toPrivateIPResponse(info))
}

func (h *Handler) updatePrivateIP(w http.ResponseWriter, r *http.Request, id string) {
	var req privateIPRequest

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	info, err := h.extras.UpdatePrivateIP(r.Context(), id, req.DisplayName, req.HostnameLabel)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, h.toPrivateIPResponse(info))
}

func (h *Handler) deletePrivateIP(w http.ResponseWriter, r *http.Request, id string) {
	if err := h.extras.DeletePrivateIP(r.Context(), id); err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusNoContent, nil)
}

func (h *Handler) toPrivateIPResponse(info *netdriver.OCIPrivateIP) privateIPResponse {
	return privateIPResponse{
		ID:            info.ID,
		CompartmentID: h.compartmentOf(info.ID),
		SubnetID:      info.SubnetID,
		VNICID:        info.VNICID,
		IPAddress:     info.Address,
		DisplayName:   info.Name,
		HostnameLabel: info.Hostname,
		IsPrimary:     info.IsPrimary,
		TimeCreated:   h.extras.Created(info.ID),
	}
}

// derefString reads an optional string field, defaulting to empty.
func derefString(v *string) string {
	if v == nil {
		return ""
	}

	return *v
}
