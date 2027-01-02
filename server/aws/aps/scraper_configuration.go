package aps

import "net/http"

// serveDefaultScraperConfiguration handles GET /scraperconfiguration.
func (h *Handler) serveDefaultScraperConfiguration(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)

		return
	}

	blob, err := h.aps.GetDefaultScraperConfiguration(r.Context())
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, http.StatusOK, map[string]string{subConfiguration: blob})
}
