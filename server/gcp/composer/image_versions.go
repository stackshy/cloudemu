package composer

import (
	"net/http"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	cdriver "github.com/stackshy/cloudemu/v2/services/composer/driver"
)

const imageVersionsSeg = "imageVersions"

type imageVersionWire struct {
	ImageVersionID          string   `json:"imageVersionId"`
	IsDefault               bool     `json:"isDefault,omitempty"`
	SupportedPythonVersions []string `json:"supportedPythonVersions,omitempty"`
}

type listImageVersionsResponse struct {
	ImageVersions []imageVersionWire `json:"imageVersions"`
	NextPageToken string             `json:"nextPageToken,omitempty"`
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

	size, _ := strconv.Atoi(r.URL.Query().Get("pageSize"))

	page, err := pagination.KeyedPage(versions,
		func(v cdriver.ImageVersion) []string { return []string{v.ID} },
		pagination.Ascending, r.URL.Query().Get("pageToken"), size)
	if err != nil {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "invalid pageToken"))
		return
	}

	out := listImageVersionsResponse{
		ImageVersions: make([]imageVersionWire, 0, len(page.Items)), NextPageToken: page.NextPageToken,
	}
	for _, v := range page.Items {
		out.ImageVersions = append(out.ImageVersions, imageVersionWire{
			ImageVersionID: v.ID, IsDefault: v.IsDefault, SupportedPythonVersions: v.PythonVersions,
		})
	}

	gcprest.WriteJSON(w, http.StatusOK, out)
}
