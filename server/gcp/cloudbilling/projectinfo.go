package cloudbilling

import (
	"net/http"

	billingprov "github.com/stackshy/cloudemu/v2/providers/gcp/cloudbilling"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

// serveProjectBillingInfo dispatches /v1/projects/{project}/billingInfo.
func (h *Handler) serveProjectBillingInfo(w http.ResponseWriter, r *http.Request, rt route) {
	switch r.Method {
	case http.MethodGet:
		gcprest.WriteJSON(w, http.StatusOK, h.billing.GetBillingInfo(rt.project))
	case http.MethodPut:
		h.updateBillingInfo(w, r, rt)
	default:
		writeUnsupported(w)
	}
}

// updateBillingInfo links (or unlinks) a project to a billing account.
func (h *Handler) updateBillingInfo(w http.ResponseWriter, r *http.Request, rt route) {
	var in billingprov.ProjectBillingInfo
	if !gcprest.DecodeJSON(w, r, &in) {
		return
	}

	pi, err := h.billing.UpdateBillingInfo(rt.project, in.BillingAccountName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, pi)
}
