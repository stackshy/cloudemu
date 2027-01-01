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
	Locations []locationResource `json:"locations"`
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

	var out listLocationsResponse

	for _, id := range backend.Locations() {
		out.Locations = append(out.Locations,
			locationResource{Name: "projects/" + project + "/locations/" + id, LocationID: id})
	}

	writeJSON(w, http.StatusOK, out)
}
