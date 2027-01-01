package vnet

import (
	"cmp"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// ARM UpdateTags PATCH handlers for the core VNet-family resources
// (virtualNetworks, networkSecurityGroups, routeTables, publicIPAddresses,
// natGateways, networkInterfaces). Each armnetwork *Client.UpdateTags is a
// synchronous PATCH that answers 200 with the full resource, and REPLACES the
// tag collection wholesale; it does not merge (tags:{} wipes every tag). The
// resource's other properties are left intact. subnets are NOT independently
// taggable in Azure (their tags live on the parent virtual network), so they get
// no UpdateTags handler.
//
// The replacement is one provider call (ReplaceTags), which also keeps the
// wire-internal cloudemu: anchor tags so the (rg, name) lookup keeps resolving
// after the user tags are replaced.

// tagReplacer returns the wholesale-tag-replacement surface if the networking
// driver implements it (the Azure provider does).
func (h *Handler) tagReplacer() (netdriver.AzureNetworkTagReplacer, bool) {
	svc, ok := h.net.(netdriver.AzureNetworkTagReplacer)

	return svc, ok
}

// writeNoTagReplacer answers an UpdateTags on a driver without ReplaceTags.
func writeNoTagReplacer(w http.ResponseWriter) {
	azurearm.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "UpdateTags is not supported by this networking driver"))
}

// decodeTagsPatch reads an UpdateTags body and returns the driver's tag
// replacer. On failure it has written the error.
func (h *Handler) decodeTagsPatch(w http.ResponseWriter, r *http.Request) (armTagsObject, netdriver.AzureNetworkTagReplacer, bool) {
	var req armTagsObject

	if !azurearm.DecodeJSON(w, r, &req) {
		return req, nil, false
	}

	svc, ok := h.tagReplacer()
	if !ok {
		writeNoTagReplacer(w)
		return req, nil, false
	}

	return req, svc, true
}

// patchAnchored applies an UpdateTags body to a resource found by find, whose
// provider id is idOf. It returns the resource as it stands after the PATCH.
// On failure it has written the error.
func patchAnchored[T any](w http.ResponseWriter, r *http.Request, h *Handler, kind string,
	find func() (T, error), idOf func(T) string,
) (T, bool) {
	req, svc, ok := h.decodeTagsPatch(w, r)
	if !ok {
		var zero T
		return zero, false
	}

	info, err := find()
	if err != nil {
		azurearm.WriteCErr(w, err)
		return info, false
	}

	if req.Tags == nil {
		return info, true
	}

	if err = svc.ReplaceTags(r.Context(), kind, idOf(info), req.Tags); err != nil {
		azurearm.WriteCErr(w, err)
		return info, false
	}

	if info, err = find(); err != nil {
		azurearm.WriteCErr(w, err)
		return info, false
	}

	return info, true
}

// patchKeyed applies an UpdateTags body to a resource keyed by resource group
// and name, which get reads. It returns the resource as it stands after the
// PATCH. On failure it has written the error.
//
//nolint:gocritic // rp is a request-scoped value
func patchKeyed[T any](w http.ResponseWriter, r *http.Request, h *Handler, rp azurearm.ResourcePath, kind string,
	get func() (T, error),
) (T, bool) {
	var req armTagsObject

	if !azurearm.DecodeJSON(w, r, &req) {
		var zero T
		return zero, false
	}

	got, err := get()
	if err != nil {
		azurearm.WriteCErr(w, err)
		return got, false
	}

	if req.Tags == nil {
		return got, true
	}

	svc, ok := h.tagReplacer()
	if !ok {
		writeNoTagReplacer(w)
		return got, false
	}

	replaceErr := svc.ReplaceTags(r.Context(), kind, rp.ResourceGroup+"/"+rp.ResourceName, req.Tags)
	if replaceErr == nil || cerrors.IsNotFound(replaceErr) {
		// A resource deleted since the first read answers as absent.
		got, err = get()
	}

	if err = cmp.Or(err, replaceErr); err != nil {
		azurearm.WriteCErr(w, err)
		return got, false
	}

	return got, true
}

//nolint:gocritic,dupl // rp is request-scoped; the UpdateTags handlers share one shape over distinct types
func (h *Handler) patchVNet(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	info, ok := patchAnchored(w, r, h, netdriver.AzureTagKindVirtualNetworks,
		func() (*netdriver.VPCInfo, error) {
			return findVNetInGroup(r.Context(), h.net, rp.ResourceGroup, rp.ResourceName)
		},
		func(v *netdriver.VPCInfo) string { return v.ID })
	if ok {
		azurearm.WriteJSON(w, http.StatusOK, h.vnetResponse(r.Context(), info, rp))
	}
}

//nolint:gocritic,dupl // rp is request-scoped; the UpdateTags handlers share one shape over distinct types
func (h *Handler) patchNSG(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	info, ok := patchAnchored(w, r, h, netdriver.AzureTagKindSecurityGroups,
		func() (*netdriver.SecurityGroupInfo, error) {
			return findNSGInGroup(r.Context(), h.net, rp.ResourceGroup, rp.ResourceName)
		},
		func(sg *netdriver.SecurityGroupInfo) string { return sg.ID })
	if ok {
		azurearm.WriteJSON(w, http.StatusOK, h.nsgResponse(r.Context(), info, rp))
	}
}

//nolint:gocritic,dupl // rp is request-scoped; the UpdateTags handlers share one shape over distinct types
func (h *Handler) patchPublicIP(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	info, ok := patchAnchored(w, r, h, netdriver.AzureTagKindPublicIPAddresses,
		func() (*netdriver.ElasticIP, error) {
			return findPublicIPByName(r.Context(), h.net, rp.ResourceGroup, rp.ResourceName)
		},
		func(e *netdriver.ElasticIP) string { return e.AllocationID })
	if ok {
		azurearm.WriteJSON(w, http.StatusOK, h.toPublicIPResponse(r.Context(), info, rp))
	}
}

//nolint:gocritic,dupl // rp is request-scoped; the UpdateTags handlers share one shape over distinct types
func (h *Handler) patchNATGateway(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	info, ok := patchAnchored(w, r, h, netdriver.AzureTagKindNATGateways,
		func() (*netdriver.NATGateway, error) {
			return findNATGatewayByName(r.Context(), h.net, rp.ResourceGroup, rp.ResourceName)
		},
		func(n *netdriver.NATGateway) string { return n.ID })
	if ok {
		azurearm.WriteJSON(w, http.StatusOK, h.natGatewayResponse(r.Context(), info, rp))
	}
}

// patchRouteTable replaces a route table's tags. Route-table tags live in the
// Azure route-table metadata store (not the cross-cloud anchor), and hold only
// user tags.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) patchRouteTable(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	info, ok := patchAnchored(w, r, h, netdriver.AzureTagKindRouteTables,
		func() (*netdriver.RouteTable, error) {
			return h.findRouteTableInGroup(r.Context(), rp.ResourceGroup, rp.ResourceName)
		},
		func(rt *netdriver.RouteTable) string { return rt.ID })
	if ok {
		azurearm.WriteJSON(w, http.StatusOK, h.routeTableResponse(r.Context(), info, rp))
	}
}

// patchNIC replaces a network interface's tags. NIC tags are user-only (the NIC
// store is keyed by (rg, name), not by anchor tags).
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) patchNIC(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, svc netdriver.AzureNetworkInterfaces) {
	nic, ok := patchAnchored(w, r, h, netdriver.AzureTagKindNetworkInterfaces,
		func() (*netdriver.AzureNIC, error) {
			return svc.GetNetworkInterface(r.Context(), rp.ResourceGroup, rp.ResourceName)
		},
		func(*netdriver.AzureNIC) string { return rp.ResourceGroup + "/" + rp.ResourceName })
	if ok {
		azurearm.WriteJSON(w, http.StatusOK, toNICResponse(nic, rp))
	}
}
