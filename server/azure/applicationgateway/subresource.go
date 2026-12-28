package applicationgateway

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	agdriver "github.com/stackshy/cloudemu/v2/services/applicationgateway/driver"
)

// serveSubResource serves a request addressing one nested collection of the
// gateway. Application Gateway has NO standalone child ARM operation groups:
// every child is created and mutated only through the whole-gateway PUT. So a
// sub-resource path is served read-only: GET reflects the inline children (with
// their stamped ids), and any mutation (PUT/DELETE) is 405. An unknown or
// deferred (unmodeled) collection segment is 404, since only the modeled
// collections carry stamped, individually-addressable ids.
func (h *Handler) serveSubResource(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if !isModeledCollection(rp.SubResource) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonNotFound,
			"unknown application gateway sub-resource "+rp.SubResource))

		return
	}

	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	if rp.SubResourceName == "" {
		h.listSubResource(w, r, rp)
		return
	}

	h.getSubResource(w, r, rp)
}

// listSubResource handles GET .../applicationGateways/{name}/{collection}: every
// modeled child of that collection on the gateway.
func (h *Handler) listSubResource(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	gw, err := h.gw.GetAzureApplicationGateway(r.Context(), rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	gwID := azurearm.BuildResourceID(rp.Subscription, rp.ResourceGroup, providerName, typeAppGws, rp.ResourceName)
	children := childrenJSON(gwID, rp.SubResource, gw.Collections[rp.SubResource])

	azurearm.WriteJSON(w, http.StatusOK, subResourceListResult{Value: children})
}

// getSubResource handles GET .../applicationGateways/{name}/{collection}/{child}:
// the one addressed child.
func (h *Handler) getSubResource(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	child, err := h.gw.GetAzureApplicationGatewayChild(
		r.Context(), rp.ResourceGroup, rp.ResourceName, rp.SubResource, rp.SubResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	gwID := azurearm.BuildResourceID(rp.Subscription, rp.ResourceGroup, providerName, typeAppGws, rp.ResourceName)

	azurearm.WriteJSON(w, http.StatusOK, childrenJSON(gwID, rp.SubResource, []agdriver.AzureAppGatewayChild{*child})[0])
}
