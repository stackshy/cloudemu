package vnet

import (
	"context"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// routeVNetPeering serves the VirtualNetworkPeeringsClient sub-resource
// surface: PUT/GET/DELETE .../virtualNetworks/{vn}/virtualNetworkPeerings/{n}
// and GET .../virtualNetworks/{vn}/virtualNetworkPeerings (list). Registered
// from routeVNet before any whole-VNet handler ever sees the request, so a
// standalone peering op mutates only the addressed peering and preserves the
// VNet (and every sibling peering on it).
//
//nolint:gocritic,dupl // rp is request-scoped; mirrors routeSecurityRule over a distinct sub-resource by design
func (h *Handler) routeVNetPeering(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	if azurearm.TooDeep(w, r, &rp, childMaxDepth) {
		return
	}

	if rp.SubResourceName == "" {
		if r.Method != http.MethodGet {
			azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
			return
		}

		h.listVNetPeerings(w, r, rp)

		return
	}

	switch r.Method {
	case http.MethodPut:
		h.putVNetPeering(w, r, rp)
	case http.MethodGet:
		h.getVNetPeering(w, r, rp)
	case http.MethodDelete:
		h.deleteVNetPeering(w, r, rp)
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
	}
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) listVNetPeerings(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	meta, ok := h.azureMeta()
	if !ok {
		azurearm.WriteJSON(w, http.StatusOK, vnetPeeringListResponse{Value: []vnetPeeringResponse{}})
		return
	}

	vnet, err := findVNetInGroup(r.Context(), h.net, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := vnetPeeringListResponse{Value: []vnetPeeringResponse{}}

	for _, p := range meta.ListAzureVNetPeerings(r.Context(), vnet.ID) {
		out.Value = append(out.Value, toVNetPeeringResponse(p, rp))
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) getVNetPeering(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	if _, ok := h.azureMeta(); !ok {
		azurearm.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "virtual network peerings are not supported by this networking driver"))

		return
	}

	vnet, err := findVNetInGroup(r.Context(), h.net, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	p, err := findChild(r.Context(), h.net, vnet.ID, rp.SubResourceName, netdriver.AzureNetworkChildLookup.FindAzureVNetPeering)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toVNetPeeringResponse(*p, rp))
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) putVNetPeering(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	meta, ok := h.azureMeta()
	if !ok {
		azurearm.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "virtual network peerings are not supported by this networking driver"))

		return
	}

	vnet, err := findVNetInGroup(r.Context(), h.net, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	var body vnetPeeringRequest

	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	localID := azurearm.BuildResourceID(rp.Subscription, rp.ResourceGroup, providerName, typeVNet, rp.ResourceName)

	peering := netdriver.AzureVNetPeering{
		Name:                      rp.SubResourceName,
		RemoteVirtualNetworkID:    refID(body.Properties.RemoteVirtualNetwork),
		AllowVirtualNetworkAccess: boolOr(body.Properties.AllowVirtualNetworkAccess, true),
		AllowForwardedTraffic:     boolOr(body.Properties.AllowForwardedTraffic, false),
		AllowGatewayTransit:       boolOr(body.Properties.AllowGatewayTransit, false),
		UseRemoteGateways:         boolOr(body.Properties.UseRemoteGateways, false),
		PeeringState:              netdriver.AzurePeeringStateInitiated,
	}

	// A peering stays Initiated until its reciprocal peering (one on the
	// remote VNet pointing back at this one) also exists, at which point real
	// ARM reports both sides Connected; see the peeringState citation on
	// AzureVNetPeering in services/networking/driver/azure_network_metadata.go.
	remoteID, reciprocal := h.reciprocalPeering(r.Context(), meta, peering.RemoteVirtualNetworkID, localID)
	if reciprocal != "" {
		peering.PeeringState = netdriver.AzurePeeringStateConnected
	}

	updated, err := meta.UpsertAzureVNetPeering(r.Context(), vnet.ID, peering)
	if err != nil {
		writePeeringErr(w, err, localID+"/"+subResVNetPeerings+"/"+rp.SubResourceName, localID, peering.RemoteVirtualNetworkID)
		return
	}

	if reciprocal != "" {
		_ = meta.SetAzureVNetPeeringState(r.Context(), remoteID, reciprocal, netdriver.AzurePeeringStateConnected)
	}

	writeAcceptedAsync(w, r, toVNetPeeringResponse(updated, rp))
}

// reciprocalPeering returns the driver id of the remote VNet and the name of
// the peering on it that points back at localVNetARMID, the other half of a
// two-way peering. The name is empty when there is none.
func (h *Handler) reciprocalPeering(
	ctx context.Context, meta netdriver.AzureNetworkMetadata, remoteVNetARMID, localVNetARMID string,
) (remoteID, name string) {
	rp, parsed := azurearm.ParsePath(remoteVNetARMID)
	if !parsed || rp.ResourceType != typeVNet {
		return "", ""
	}

	// The two networks can be in different subscriptions.
	ctx = scope.WithSubscription(ctx, rp.Subscription)

	remote, err := findVNetInGroup(ctx, h.net, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		return "", ""
	}

	for _, p := range meta.ListAzureVNetPeerings(ctx, remote.ID) {
		if strings.EqualFold(p.RemoteVirtualNetworkID, localVNetARMID) {
			return remote.ID, p.Name
		}
	}

	return remote.ID, ""
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) deleteVNetPeering(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	meta, ok := h.azureMeta()
	if !ok {
		azurearm.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "virtual network peerings are not supported by this networking driver"))

		return
	}

	vnet, err := findVNetInGroup(r.Context(), h.net, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	// Capture the peering's remote VNet before deleting it so the reciprocal
	// side can be transitioned to Disconnected afterward.
	deleted, hadPeering := meta.GetAzureVNetPeering(r.Context(), vnet.ID, rp.SubResourceName)

	if err := meta.DeleteAzureVNetPeering(r.Context(), vnet.ID, rp.SubResourceName); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	if hadPeering {
		localID := azurearm.BuildResourceID(rp.Subscription, rp.ResourceGroup, providerName, typeVNet, rp.ResourceName)
		h.disconnectReciprocalPeering(r.Context(), meta, deleted.RemoteVirtualNetworkID, localID)
	}

	writeAcceptedAsync(w, r, nil)
}

// disconnectReciprocalPeering transitions the surviving reciprocal peering (the
// one on the remote VNet pointing back at localVNetARMID) to Disconnected after
// its counterpart has been deleted, matching real ARM: deleting one side of a
// two-way peering leaves the other side stuck in Disconnected rather than
// Connected. Best-effort: a remote VNet or reciprocal that can't be resolved
// (e.g. it never existed, or the delete already removed both sides) is a no-op.
func (h *Handler) disconnectReciprocalPeering(
	ctx context.Context, meta netdriver.AzureNetworkMetadata, remoteVNetARMID, localVNetARMID string,
) {
	remoteID, reciprocal := h.reciprocalPeering(ctx, meta, remoteVNetARMID, localVNetARMID)
	if reciprocal == "" {
		return
	}

	_ = meta.SetAzureVNetPeeringState(ctx, remoteID, reciprocal, netdriver.AzurePeeringStateDisconnected)
}

//nolint:gocritic // rp is a request-scoped value
func toVNetPeeringResponse(p netdriver.AzureVNetPeering, rp azurearm.ResourcePath) vnetPeeringResponse {
	id := azurearm.BuildResourceID(rp.Subscription, rp.ResourceGroup, providerName, typeVNet, rp.ResourceName) +
		"/virtualNetworkPeerings/" + p.Name

	return vnetPeeringResponse{
		ID:   id,
		Name: p.Name,
		Etag: etagOf(id),
		Properties: vnetPeeringResponseProps{
			ProvisioningState:         provisioningSucceeded,
			PeeringState:              p.PeeringState,
			RemoteVirtualNetwork:      &armIDRef{ID: p.RemoteVirtualNetworkID},
			RemoteAddressSpace:        &addressSpace{AddressPrefixes: p.RemoteAddressSpace},
			AllowVirtualNetworkAccess: p.AllowVirtualNetworkAccess,
			AllowForwardedTraffic:     p.AllowForwardedTraffic,
			AllowGatewayTransit:       p.AllowGatewayTransit,
			UseRemoteGateways:         p.UseRemoteGateways,
		},
	}
}

// boolOr returns *v, or def when v is nil (the request body omitted the
// field entirely).
func boolOr(v *bool, def bool) bool {
	if v == nil {
		return def
	}

	return *v
}

// writePeeringErr answers a refused peering; an address-space overlap gets
// ARM's VnetAddressSpacesOverlap message naming both VNets.
func writePeeringErr(w http.ResponseWriter, err error, peeringID, localID, remoteID string) {
	if cerrors.ReasonOf(err) == netdriver.AzureReasonVnetAddressSpacesOverlap {
		overlap, _ := cerrors.DetailOf[netdriver.AzureOverlappingPrefixes](err)

		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonVnetAddressSpacesOverlap,
			"Cannot create or update peering "+peeringID+
				". Virtual networks "+localID+" and "+remoteID+
				" cannot be peered because their address spaces overlap. Overlapping address prefixes: "+strings.Join(overlap.Prefixes, ", ")))

		return
	}

	azurearm.WriteCErr(w, err)
}
