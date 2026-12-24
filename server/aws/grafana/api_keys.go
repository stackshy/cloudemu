package grafana

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/grafana/driver"
)

// apiKeyResponse answers both API key operations. Key is the secret, set only by
// the create.
type apiKeyResponse struct {
	Key         string `json:"key,omitempty"`
	KeyName     string `json:"keyName"`
	WorkspaceID string `json:"workspaceId"`
}

func (h *Handler) createAPIKey(w http.ResponseWriter, r *http.Request, segs []string) {
	var in driver.CreateAPIKeyInput
	if !decodeBody(w, r, &in) {
		return
	}

	in.WorkspaceID = segs[segWorkspace]

	key, err := h.g.CreateWorkspaceAPIKey(r.Context(), &in)
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, http.StatusOK, apiKeyResponse{Key: key, KeyName: in.Name, WorkspaceID: in.WorkspaceID})
}

func (h *Handler) deleteAPIKey(w http.ResponseWriter, r *http.Request, segs []string) {
	workspaceID, keyName := segs[segWorkspace], segs[segChild]

	if err := h.g.DeleteWorkspaceAPIKey(r.Context(), workspaceID, keyName); err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, http.StatusOK, apiKeyResponse{KeyName: keyName, WorkspaceID: workspaceID})
}
