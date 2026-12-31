package composer

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

const imageVersionsSeg = "imageVersions"

type imageVersionWire struct {
	ImageVersionID          string   `json:"imageVersionId"`
	IsDefault               bool     `json:"isDefault,omitempty"`
	SupportedPythonVersions []string `json:"supportedPythonVersions,omitempty"`
}

type listImageVersionsResponse struct {
	ImageVersions []imageVersionWire `json:"imageVersions"`
}

func (h *Handler) serveImageVersions(w http.ResponseWriter, r *http.Request, rt route) {
	if r.Method != http.MethodGet || rt.name != "" {
		writeMethodNotAllowed(w)
		return
	}

	versions, err := h.db.ListImageVersions(r.Context(), rt.project, rt.location)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	out := listImageVersionsResponse{ImageVersions: make([]imageVersionWire, 0, len(versions))}
	for _, v := range versions {
		out.ImageVersions = append(out.ImageVersions, imageVersionWire{
			ImageVersionID: v.ID, IsDefault: v.IsDefault, SupportedPythonVersions: v.PythonVersions,
		})
	}

	gcprest.WriteJSON(w, http.StatusOK, out)
}
