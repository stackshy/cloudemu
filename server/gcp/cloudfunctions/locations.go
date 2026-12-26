package cloudfunctions

import (
	"net/http"
)

// locator is the backend's region catalog, which has no equivalent in the
// portable serverless driver.
type locator interface {
	Locations() []string
	DefaultLocation() string
}

type locationResource struct {
	Name       string `json:"name"`
	LocationID string `json:"locationId"`
}

type listLocationsResponse struct {
	Locations     []locationResource `json:"locations"`
	NextPageToken string             `json:"nextPageToken,omitempty"`
}

// isLocationsList reports the split path {project}/locations.
func isLocationsList(parts []string) bool {
	return len(parts) == 2 && parts[1] == locationsSeg
}

// listLocations serves GET /v1/projects/{p}/locations, which gcloud calls
// before a 1st gen list.
func (h *Handler) listLocations(w http.ResponseWriter, r *http.Request, project string) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}

	backend, ok := h.fn.(locator)
	if !ok {
		writeError(w, http.StatusNotImplemented, "UNIMPLEMENTED", "locations are not available from this backend")
		return
	}

	ids := backend.Locations()
	all := make([]locationResource, 0, len(ids))

	for _, id := range ids {
		all = append(all,
			locationResource{Name: "projects/" + project + "/locations/" + id, LocationID: id})
	}

	page, next, err := paginate(len(all), r.URL.Query())
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, listLocationsResponse{Locations: all[page.start:page.end], NextPageToken: next})
}
