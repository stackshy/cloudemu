package cloudbilling

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	"github.com/stackshy/cloudemu/v2/services/cloudbilling/driver"
)

// serveProjectBillingInfo dispatches /v1/projects/{project}/billingInfo.
func (h *Handler) serveProjectBillingInfo(w http.ResponseWriter, r *http.Request, rt route) {
	switch r.Method {
	case http.MethodGet:
		h.getBillingInfo(w, r, rt)
	case http.MethodPut:
		h.updateBillingInfo(w, r, rt)
	default:
		writeUnsupported(w)
	}
}

func (h *Handler) getBillingInfo(w http.ResponseWriter, r *http.Request, rt route) {
	pi, err := h.billing.GetProjectBillingInfo(r.Context(), rt.project)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, pi)
}

// updateBillingInfo links (or unlinks) a project to a billing account.
func (h *Handler) updateBillingInfo(w http.ResponseWriter, r *http.Request, rt route) {
	var in driver.ProjectBillingInfo
	if !gcprest.DecodeJSON(w, r, &in) {
		return
	}

	pi, err := h.billing.UpdateProjectBillingInfo(r.Context(), rt.project, in.BillingAccountName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, pi)
}
