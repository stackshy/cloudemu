package loadbalancer

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

// validateURLMap answers urlMaps.validate with the load result of the URL map
// in the request body.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) validateURLMap(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	var req struct {
		Resource map[string]any `json:"resource"`
	}

	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	result := map[string]any{fieldLoadSucceeded: true, fieldTestPassed: true}
	if err := h.gce.CheckGCPReferences(r.Context(), resourceURLMaps, scopeKeyOf(rp), req.Resource); err != nil {
		result = map[string]any{fieldLoadSucceeded: false, fieldTestPassed: false, "loadErrors": []string{err.Error()}}
	}

	gcprest.WriteJSON(w, http.StatusOK, map[string]any{"result": result})
}
