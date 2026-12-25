package cloudbilling

import (
	"net/http"

	billingprov "github.com/stackshy/cloudemu/v2/providers/gcp/cloudbilling"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

// serveServices dispatches /v1/services.
func (h *Handler) serveServices(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeUnsupported(w)
		return
	}

	page, next := paginate(billingprov.Services(), r)
	gcprest.WriteJSON(w, http.StatusOK, listServicesResponse{Services: page, NextPageToken: next})
}

// serveSkus dispatches /v1/services/{service}/skus.
func (h *Handler) serveSkus(w http.ResponseWriter, r *http.Request, rt route) {
	if r.Method != http.MethodGet {
		writeUnsupported(w)
		return
	}

	all, ok := billingprov.SKUs(rt.serviceID)
	if !ok {
		gcprest.WriteError(w, http.StatusNotFound, "notFound", "service not found: "+rt.serviceID)
		return
	}

	page, next := paginate(all, r)
	gcprest.WriteJSON(w, http.StatusOK, listSkusResponse{Skus: page, NextPageToken: next})
}
