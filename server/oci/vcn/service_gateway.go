package vcn

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// Service gateways.

func (h *Handler) serviceGatewayOps() crud {
	return crud{
		create: h.createServiceGateway,
		list:   h.listServiceGateways,
		get:    h.getServiceGateway,
		update: h.updateServiceGateway,
		remove: h.deleteServiceGateway,
	}
}

func (h *Handler) createServiceGateway(w http.ResponseWriter, r *http.Request) {
	var req serviceGatewayRequest

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	serviceIDs := make([]string, 0, len(req.Services))
	for i := range req.Services {
		serviceIDs = append(serviceIDs, req.Services[i].ServiceID)
	}

	info, err := h.extras.CreateServiceGateway(r.Context(), netdriver.OCIServiceGatewaySpec{
		CompartmentID: req.CompartmentID,
		VCNID:         req.VCNID,
		ServiceIDs:    serviceIDs,
		RouteTableID:  req.RouteTableID,
		Tags: withInternal(req.FreeformTags,
			tagDisplayName, req.DisplayName, tagServiceName, serviceNameOf(&req)),
	})
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, h.toServiceGatewayResponse(info))
}

func (h *Handler) listServiceGateways(w http.ResponseWriter, r *http.Request) {
	compartmentID, given := ocirest.RequireCompartmentID(w, r)
	if !given {
		return
	}

	infos, err := h.net.DescribeVPCEndpoints(r.Context(), nil)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	scopedList(h, w, r, compartmentID, infos,
		func(v *netdriver.VPCEndpoint) (string, string) { return v.ID, v.VPCID },
		h.toServiceGatewayResponse)
}

func (h *Handler) getServiceGateway(w http.ResponseWriter, r *http.Request, id string) {
	info, err := h.extras.GetServiceGateway(r.Context(), id)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, h.toServiceGatewayResponse(info))
}

func (h *Handler) updateServiceGateway(w http.ResponseWriter, r *http.Request, id string) {
	existing, err := h.extras.GetServiceGateway(r.Context(), id)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	var req serviceGatewayRequest

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	// Left empty when the request omits it, which keeps the current setting.
	var blockTraffic string
	if req.BlockTraffic != nil {
		blockTraffic = boolText(*req.BlockTraffic)
	}

	cfg := netdriver.VPCEndpointConfig{Tags: updatedTags(existing.Tags, req.FreeformTags,
		tagDisplayName, req.DisplayName, tagServiceName, serviceNameOf(&req), tagBlockTraffic, blockTraffic)}

	if len(req.Services) > 0 {
		cfg.ServiceName = req.Services[0].ServiceID
	}

	if req.RouteTableID != "" {
		cfg.RouteTableIDs = []string{req.RouteTableID}
	}

	info, err := h.net.ModifyVPCEndpoint(r.Context(), id, cfg)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, h.toServiceGatewayResponse(info))
}

func (h *Handler) deleteServiceGateway(w http.ResponseWriter, r *http.Request, id string) {
	if err := h.net.DeleteVPCEndpoint(r.Context(), id); err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusNoContent, nil)
}

func (h *Handler) toServiceGatewayResponse(info *netdriver.VPCEndpoint) serviceGatewayResponse {
	var routeTableID string
	if len(info.RouteTableIDs) > 0 {
		routeTableID = info.RouteTableIDs[0]
	}

	return serviceGatewayResponse{
		ID:            info.ID,
		CompartmentID: h.compartmentOf(info.ID),
		VCNID:         info.VPCID,
		DisplayName:   tagOr(info.Tags, tagDisplayName, ""),
		Services: []gatewayService{{
			ServiceID:   info.ServiceName,
			ServiceName: tagOr(info.Tags, tagServiceName, ""),
		}},
		RouteTableID:   routeTableID,
		BlockTraffic:   boolTag(info.Tags, tagBlockTraffic),
		LifecycleState: info.State,
		TimeCreated:    info.CreatedAt,
		FreeformTags:   freeformOf(info.Tags),
		DefinedTags:    definedTags{},
	}
}

// serviceNameOf returns the human name of the first service in a request.
func serviceNameOf(req *serviceGatewayRequest) string {
	if len(req.Services) == 0 {
		return ""
	}

	return req.Services[0].ServiceName
}
