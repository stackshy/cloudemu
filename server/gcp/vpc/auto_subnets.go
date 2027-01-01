package vpc

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

// switchToCustomMode serves networks.switchToCustomMode.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) switchToCustomMode(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if err := h.gce.SwitchToCustomModeGCP(r.Context(), rp.ResourceName); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteComputeOperation(w, r, hostOf(r))
}
