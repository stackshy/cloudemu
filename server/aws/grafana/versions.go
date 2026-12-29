package grafana

import "net/http"

type listVersionsResponse struct {
	GrafanaVersions []string `json:"grafanaVersions"`
	NextToken       string   `json:"nextToken,omitempty"`
}

func (h *Handler) listVersions(w http.ResponseWriter, r *http.Request, _ []string) {
	page, ok := pageParams(w, r)
	if !ok {
		return
	}

	versions, next, err := h.g.ListVersions(r.Context(), r.URL.Query().Get("workspace-id"), page)
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, http.StatusOK, listVersionsResponse{GrafanaVersions: orEmptyStrings(versions), NextToken: next})
}
