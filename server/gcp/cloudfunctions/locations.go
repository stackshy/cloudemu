package cloudfunctions

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
)

const environmentGen2 = "GEN_2"

// locator is the backend's region catalog, which has no equivalent in the
// portable serverless driver.
type locator interface {
	Locations() []string
	DefaultLocation() string
}

type locationResource struct {
	Name       string `json:"name"`
	LocationID string `json:"locationId"`
	// Metadata is a v2 LocationMetadata, which v1 does not have.
	Metadata map[string]any `json:"metadata,omitempty"`
}

type listLocationsResponse struct {
	Locations     []locationResource `json:"locations"`
	NextPageToken string             `json:"nextPageToken,omitempty"`
}

// isLocationsList reports the split path {project}/locations.
func isLocationsList(parts []string) bool {
	return len(parts) == 2 && parts[1] == locationsSeg
}

// matchesLocationsList reports whether a locations list request is for Cloud
// Functions. Other services share the path: Cloud Run gets the requests of
// gcloud run, and one hinted for another API is not for this handler.
func matchesLocationsList(r *http.Request) bool {
	api := sharedpath.API(r)

	return (api == "" || api == sharedpath.CloudFunctions) && !callsCloudRun(r)
}

// v2LocationMetadata is the google.cloud.functions.v2.LocationMetadata of a
// location with the generations it supports.
func (h *Handler) v2LocationMetadata(location string) map[string]any {
	var environments []string

	for _, env := range []string{environmentGen1, environmentGen2} {
		if h.functionRules().CheckFunctionLocation(location, env) == nil {
			environments = append(environments, env)
		}
	}

	return map[string]any{
		anyTypeKey:     "type.googleapis.com/google.cloud.functions.v2.LocationMetadata",
		"environments": environments,
	}
}

// listLocations serves GET /{version}/projects/{p}/locations. gcloud calls the
// v1 one before a 1st gen list. The v1 API, for environment GEN_1, lists the
// locations of 1st gen functions; the v2 one lists all with their metadata.
func (h *Handler) listLocations(w http.ResponseWriter, r *http.Request, project, environment string) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}

	backend, ok := h.fn.(locator)
	if !ok {
		writeError(w, http.StatusNotImplemented, "UNIMPLEMENTED", "locations are not available from this backend")
		return
	}

	filter, ok := compileFilter(w, r)
	if !ok {
		return
	}

	ids := backend.Locations()
	all := make([]locationResource, 0, len(ids))

	for _, id := range ids {
		if h.functionRules().CheckFunctionLocation(id, environment) != nil {
			continue
		}

		loc := locationResource{Name: "projects/" + project + "/locations/" + id, LocationID: id}
		if environment == environmentGen2 {
			loc.Metadata = h.v2LocationMetadata(id)
		}

		if filter.Match(loc) {
			all = append(all, loc)
		}
	}

	page, next, err := paginate(len(all), r.URL.Query())
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, listLocationsResponse{Locations: all[page.start:page.end], NextPageToken: next})
}
