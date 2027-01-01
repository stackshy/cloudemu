package postgresflex

import (
	"context"
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

type armVirtualEndpoint struct {
	ID         string                 `json:"id,omitempty"`
	Name       string                 `json:"name,omitempty"`
	Type       string                 `json:"type,omitempty"`
	Properties *armVirtualEndpointCfg `json:"properties,omitempty"`
}

type armVirtualEndpointCfg struct {
	EndpointType     string   `json:"endpointType,omitempty"`
	Members          []string `json:"members,omitempty"`
	VirtualEndpoints []string `json:"virtualEndpoints,omitempty"`
}

// serveVirtualEndpoint answers flexibleServers/{s}/virtualendpoints[/{name}].
func (h *Handler) serveVirtualEndpoint(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	eps, ok := h.db.(rdsdriver.VirtualEndpoints)
	if !ok {
		writeUnsupported(w, subVirtualEndpoints)
		return
	}

	if _, ok := h.lookupInScope(w, r, rp); !ok {
		return
	}

	ctx, server, name := r.Context(), rp.ResourceName, rp.SubResourceName

	if name == "" {
		if r.Method != http.MethodGet {
			writeMethodNotAllowed(w)
			return
		}

		items, err := eps.ListVirtualEndpoints(ctx, server)
		writeList(w, items, err, func(e *rdsdriver.VirtualEndpoint) armVirtualEndpoint { return toARMVirtualEndpoint(e, rp) })

		return
	}

	switch r.Method {
	case http.MethodGet:
		e, err := eps.GetVirtualEndpoint(ctx, server, name)
		if err != nil {
			azurearm.WriteCErr(w, err)
			return
		}

		azurearm.WriteJSON(w, http.StatusOK, toARMVirtualEndpoint(e, rp))
	case http.MethodPut:
		writeEndpoint(w, r, rp, eps.SetVirtualEndpoint)
	case http.MethodPatch:
		writeEndpoint(w, r, rp, eps.UpdateVirtualEndpoint)
	case http.MethodDelete:
		writeDeleted(w, r, eps.DeleteVirtualEndpoint(ctx, server, name))
	default:
		writeMethodNotAllowed(w)
	}
}

func writeEndpoint(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath,
	write func(context.Context, rdsdriver.VirtualEndpointConfig) (*rdsdriver.VirtualEndpoint, error),
) {
	var body armVirtualEndpoint
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	cfg := rdsdriver.VirtualEndpointConfig{Server: rp.ResourceName, Name: rp.SubResourceName}
	if p := body.Properties; p != nil {
		cfg.EndpointType, cfg.Members = p.EndpointType, p.Members
	}

	e, err := write(r.Context(), cfg)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	writeAccepted(w, r, toARMVirtualEndpoint(e, rp))
}

func toARMVirtualEndpoint(e *rdsdriver.VirtualEndpoint, rp *azurearm.ResourcePath) armVirtualEndpoint {
	return armVirtualEndpoint{
		ID:   childResourceID(rp, subVirtualEndpoints, e.Name),
		Name: e.Name,
		Type: providerName + "/" + resourceFlexibleServers + "/" + subVirtualEndpoints,
		Properties: &armVirtualEndpointCfg{
			EndpointType: e.EndpointType, Members: e.Members, VirtualEndpoints: e.Hosts,
		},
	}
}
