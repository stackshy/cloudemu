package vpc

import (
	"context"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

const (
	addPeeringAction    = "addPeering"
	removePeeringAction = "removePeering"
	updatePeeringAction = "updatePeering"

	peeringStateActive = "ACTIVE"
)

// errPeeringsUnsupported is returned when the networking driver has no GCP
// network peerings.
var errPeeringsUnsupported = cerrors.New(cerrors.Unimplemented,
	"network peerings are not supported by this networking driver")

// networkPeering is one entry of a network's peerings[].
type networkPeering struct {
	Name                           string `json:"name"`
	Network                        string `json:"network"`
	State                          string `json:"state,omitempty"`
	StateDetails                   string `json:"stateDetails,omitempty"`
	AutoCreateRoutes               bool   `json:"autoCreateRoutes"`
	ExchangeSubnetRoutes           bool   `json:"exchangeSubnetRoutes"`
	ExportCustomRoutes             *bool  `json:"exportCustomRoutes,omitempty"`
	ImportCustomRoutes             *bool  `json:"importCustomRoutes,omitempty"`
	ExportSubnetRoutesWithPublicIP *bool  `json:"exportSubnetRoutesWithPublicIp,omitempty"`
	ImportSubnetRoutesWithPublicIP *bool  `json:"importSubnetRoutesWithPublicIp,omitempty"`
	StackType                      string `json:"stackType,omitempty"`
	UpdateStrategy                 string `json:"updateStrategy,omitempty"`
}

// peeringRequest is the body of addPeering, removePeering and updatePeering.
// addPeering takes either networkPeering or the older top-level name and
// peerNetwork.
type peeringRequest struct {
	Name           string          `json:"name"`
	PeerNetwork    string          `json:"peerNetwork"`
	NetworkPeering *networkPeering `json:"networkPeering"`
}

// serveNetworkAction serves the non-peering actions of a network (the GET
// actions and switchToCustomMode). It reports whether the action was one of them.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) serveNetworkAction(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) bool {
	if read := h.networkReadAction(rp.Action); read != nil {
		if r.Method != http.MethodGet {
			gcprest.WriteError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
			return true
		}

		read(w, r, rp)

		return true
	}

	if rp.Action != switchToCustomModeAction {
		return false
	}

	if r.Method != http.MethodPost {
		gcprest.WriteError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
		return true
	}

	h.switchToCustomMode(w, r, rp)

	return true
}

// routeNetworkAction serves the network peering actions: addPeering,
// removePeering and updatePeering.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) routeNetworkAction(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if h.serveNetworkAction(w, r, rp) {
		return
	}

	// updatePeering is a PATCH; addPeering and removePeering are POSTs.
	wantMethod := http.MethodPost
	if rp.Action == updatePeeringAction {
		wantMethod = http.MethodPatch
	}

	switch rp.Action {
	case addPeeringAction, removePeeringAction, updatePeeringAction:
		if r.Method != wantMethod {
			gcprest.WriteError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
			return
		}
	default:
		gcprest.WriteError(w, http.StatusNotFound, "notFound", "unknown network action "+rp.Action)
		return
	}

	var req peeringRequest

	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	if err := h.changePeering(r.Context(), rp, requestedPeering(&req)); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, h.ops.RecordDone(hostOf(r), rp.Project, gcprest.ScopeGlobal, "",
		resourceNetworks, rp.ResourceName, rp.Action))
}

// changePeering applies a peering action in the provider, which checks it and
// writes the network's peerings in one step.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) changePeering(ctx context.Context, rp gcprest.ResourcePath, p *networkPeering) error {
	if h.peerings == nil {
		return errPeeringsUnsupported
	}

	switch rp.Action {
	case addPeeringAction:
		return h.peerings.AddGCPPeering(ctx, rp.Project, rp.ResourceName, p.toDriver())
	case removePeeringAction:
		return h.peerings.RemoveGCPPeering(ctx, rp.Project, rp.ResourceName, p.Name)
	default:
		return h.peerings.UpdateGCPPeering(ctx, rp.Project, rp.ResourceName, p.toDriver())
	}
}

// requestedPeering reads the peering a request names, from networkPeering or
// the older top-level name and peerNetwork.
func requestedPeering(req *peeringRequest) *networkPeering {
	p := req.NetworkPeering
	if p == nil {
		p = &networkPeering{Network: req.PeerNetwork}
	}

	if p.Name == "" {
		p.Name = req.Name
	}

	return p
}

// toDriver is the peering as the provider takes it.
func (p *networkPeering) toDriver() *netdriver.GCPNetworkPeering {
	return (*netdriver.GCPNetworkPeering)(p)
}

// peeringsView renders a network's peerings[] with absolute network links and
// the live state the provider computes.
func (h *Handler) peeringsView(ctx context.Context, info *netdriver.VPCInfo, project, host string) []networkPeering {
	if h.peerings == nil {
		return nil
	}

	peerings, err := h.peerings.ListGCPPeerings(ctx, project, tagOr(info.Tags, netNameTag, info.ID))
	if err != nil {
		return nil
	}

	out := make([]networkPeering, 0, len(peerings))

	for i := range peerings {
		p := networkPeering(peerings[i])
		p.Network = gcprest.SelfLink(host, refProject(p.Network, project), gcprest.ScopeGlobal, "", resourceNetworks,
			lastSegment(p.Network))
		out = append(out, p)
	}

	return out
}
