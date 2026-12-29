package grafana

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/grafana/driver"
)

// configurationRequest is the UpdateWorkspaceConfiguration request body. A nil
// GrafanaVersion keeps the workspace's current version.
type configurationRequest struct {
	Configuration  string  `json:"configuration"`
	GrafanaVersion *string `json:"grafanaVersion"`
}

func (h *Handler) updateWorkspaceConfiguration(w http.ResponseWriter, r *http.Request, segs []string) {
	var req configurationRequest
	if !decodeBody(w, r, &req) {
		return
	}

	err := h.g.UpdateWorkspaceConfiguration(r.Context(), &driver.UpdateConfigurationInput{
		ID:             segs[segWorkspace],
		Configuration:  req.Configuration,
		GrafanaVersion: req.GrafanaVersion,
	})
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, http.StatusAccepted, map[string]any{})
}

func (h *Handler) describeWorkspaceConfiguration(w http.ResponseWriter, r *http.Request, segs []string) {
	configuration, grafanaVersion, err := h.g.DescribeWorkspaceConfiguration(r.Context(), segs[segWorkspace])
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"configuration":  configuration,
		"grafanaVersion": grafanaVersion,
	})
}
