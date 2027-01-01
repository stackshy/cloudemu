package cloudbilling

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

// serveServices dispatches /v1/services.
func (h *Handler) serveServices(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeUnsupported(w)
		return
	}

	all, err := h.billing.ListServices(r.Context())
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	page, next := paginate(all, r)
	gcprest.WriteJSON(w, http.StatusOK, listServicesResponse{Services: page, NextPageToken: next})
}

// serveSkus dispatches /v1/services/{service}/skus.
func (h *Handler) serveSkus(w http.ResponseWriter, r *http.Request, rt route) {
	if r.Method != http.MethodGet {
		writeUnsupported(w)
		return
	}

	all, err := h.billing.ListSkus(r.Context(), rt.serviceID)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	page, next := paginate(all, r)
	gcprest.WriteJSON(w, http.StatusOK, listSkusResponse{Skus: page, NextPageToken: next})
}
