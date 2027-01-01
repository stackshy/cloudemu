package grafana

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/grafana/driver"
)

// headerGrafanaToken carries the Grafana Labs token of AssociateLicense.
const headerGrafanaToken = "Grafana-Token"

func (h *Handler) associateLicense(w http.ResponseWriter, r *http.Request, segs []string) {
	out, err := h.g.AssociateLicense(r.Context(), &driver.AssociateLicenseInput{
		WorkspaceID:  segs[segWorkspace],
		LicenseType:  segs[segChild],
		GrafanaToken: r.Header.Get(headerGrafanaToken),
	})
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, http.StatusAccepted, workspaceResponse(out))
}

func (h *Handler) disassociateLicense(w http.ResponseWriter, r *http.Request, segs []string) {
	out, err := h.g.DisassociateLicense(r.Context(), segs[segWorkspace], segs[segChild])
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, http.StatusAccepted, workspaceResponse(out))
}
