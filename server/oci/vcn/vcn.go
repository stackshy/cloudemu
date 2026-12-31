package vcn

import (
	"context"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

const vcnDomainSuffix = "oraclevcn.com"

// serveVCN routes the VCN collection and the actions on a single VCN.
func (h *Handler) serveVCN(w http.ResponseWriter, r *http.Request, rt route) {
	if rt.Sub == subActions {
		h.vcnAction(w, r, rt)
		return
	}

	serveCRUD(w, r, rt, h.vcnOps())
}

// vcnAction serves the CIDR-block mutations. OCI models them as actions on the
// VCN rather than as an update, and runs them asynchronously.
func (h *Handler) vcnAction(w http.ResponseWriter, r *http.Request, rt route) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, r)
		return
	}

	switch rt.Action {
	case actionAddVCNCIDR:
		h.changeVCNCIDR(w, r, rt.ID, h.extras.AddVCNCIDR)
	case actionRemoveVCNCIDR:
		h.changeVCNCIDR(w, r, rt.ID, h.extras.RemoveVCNCIDR)
	default:
		ocirest.WriteDriverError(w, r, cerrors.New(cerrors.NotFound, "unknown action "+rt.Action))
	}
}

// changeVCNCIDR applies one CIDR-block mutation and names the work request
// its caller waits on.
func (h *Handler) changeVCNCIDR(
	w http.ResponseWriter, r *http.Request, id string,
	apply func(ctx context.Context, vcnID, cidr string) error,
) {
	var req vcnCIDRRequest

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	if err := apply(r.Context(), id, req.CIDRBlock); err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.AcceptWorkRequest(w, r)
	ocirest.WriteJSON(w, r, http.StatusAccepted, nil)
}

func (h *Handler) vcnOps() crud {
	return crud{
		create: h.createVCN,
		list:   h.listVCNs,
		get:    h.getVCN,
		update: h.updateVCN,
		remove: h.deleteVCN,
	}
}

func (h *Handler) createVCN(w http.ResponseWriter, r *http.Request) {
	var req vcnRequest

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	info, err := h.extras.CreateVCN(r.Context(), netdriver.OCIVCNSpec{
		CompartmentID: req.CompartmentID,
		CIDRBlock:     req.CIDRBlock,
		CIDRBlocks:    req.CIDRBlocks,
		Tags:          withInternal(req.FreeformTags, tagDisplayName, req.DisplayName, tagDNSLabel, req.DNSLabel),
		DefinedTags:   req.DefinedTags,
	})
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, h.toVCNResponse(info))
}

func (h *Handler) listVCNs(w http.ResponseWriter, r *http.Request) {
	compartmentID, given := ocirest.RequireCompartmentID(w, r)
	if !given {
		return
	}

	infos, err := h.extras.FindVCNs(r.Context(), netdriver.OCIVCNFilter{
		DisplayName: r.URL.Query().Get("displayName"),
		State:       r.URL.Query().Get("lifecycleState"),
	})
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	scopedList(h, w, r, compartmentID, infos,
		func(v *netdriver.VPCInfo) (string, string) { return v.ID, "" },
		h.toVCNResponse)
}

func (h *Handler) getVCN(w http.ResponseWriter, r *http.Request, id string) {
	info, err := h.extras.GetVCN(r.Context(), id)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, h.toVCNResponse(info))
}

//nolint:dupl // see updateLPG: the tag-only updates differ by request type.
func (h *Handler) updateVCN(w http.ResponseWriter, r *http.Request, id string) {
	info, err := h.extras.GetVCN(r.Context(), id)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	var req vcnRequest

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	// OCI's update model omits dnsLabel: a VCN's DNS label cannot change
	// after creation, so any label in the body is ignored and the original
	// is preserved (the empty value keeps the existing internal tag).
	tags := updatedTags(info.Tags, req.FreeformTags,
		tagDisplayName, req.DisplayName, tagDNSLabel, "")

	if err := h.extras.SetTags(id, tags); err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	info.Tags = tags

	if req.DefinedTags != nil {
		if err := h.extras.SetVCNDefinedTags(id, req.DefinedTags); err != nil {
			ocirest.WriteDriverError(w, r, err)
			return
		}

		info.DefinedTags = req.DefinedTags
	}

	ocirest.WriteJSON(w, r, http.StatusOK, h.toVCNResponse(info))
}

func (h *Handler) deleteVCN(w http.ResponseWriter, r *http.Request, id string) {
	if err := h.net.DeleteVPC(r.Context(), id); err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusNoContent, nil)
}

func (h *Handler) toVCNResponse(info *netdriver.VPCInfo) vcnResponse {
	defaults := h.extras.Defaults(info.ID)
	label := tagOr(info.Tags, tagDNSLabel, "")

	blocks := h.extras.VCNCIDRs(info.ID)
	if len(blocks) == 0 {
		blocks = []string{info.CIDRBlock}
	}

	defined := definedTags{}
	if info.DefinedTags != nil {
		defined = info.DefinedTags
	}

	return vcnResponse{
		ID:                    info.ID,
		CompartmentID:         h.compartmentOf(info.ID),
		CIDRBlock:             blocks[0],
		CIDRBlocks:            blocks,
		DisplayName:           tagOr(info.Tags, tagDisplayName, ""),
		DNSLabel:              label,
		VCNDomainName:         domainName(label, vcnDomainSuffix),
		DefaultRouteTableID:   defaults.RouteTableID,
		DefaultSecurityListID: defaults.SecurityListID,
		DefaultDHCPOptionsID:  defaults.DHCPOptionsID,
		LifecycleState:        info.State,
		TimeCreated:           h.extras.Created(info.ID),
		FreeformTags:          freeformOf(info.Tags),
		DefinedTags:           defined,
	}
}

// updatedTags is the tag map an update leaves behind: freeform tags are
// replaced when the body carries them and kept when it does not, and an
// internal attribute survives unless the update names it.
func updatedTags(existing, freeform map[string]string, kv ...string) map[string]string {
	base := freeform
	if base == nil {
		base = freeformOf(existing)
	}

	keep := make([]string, 0, len(kv))

	for i := 0; i+1 < len(kv); i += pairStride {
		value := kv[i+1]
		if value == "" {
			value = existing[kv[i]]
		}

		keep = append(keep, kv[i], value)
	}

	return withInternal(base, keep...)
}
