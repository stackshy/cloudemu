package secretmanager

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// locationRoute is a parsed /v1/projects/{p}/locations[/{l}] path.
type locationRoute struct{ project, id string }

// Segment counts of {p}/locations and {p}/locations/{l}.
const (
	locationCollectionParts = 2
	locationResourceParts   = 3
)

// parseLocationPath matches the locations collection or one location. The path
// is shared by many GCP APIs, so only a request that names this one matches.
func parseLocationPath(r *http.Request) (locationRoute, bool) {
	if !sharedpath.Is(r, sharedpath.SecretManager) {
		return locationRoute{}, false
	}

	rest, ok := strings.CutPrefix(r.URL.Path, pathPrefix)
	if !ok {
		return locationRoute{}, false
	}

	parts := strings.Split(rest, "/")
	if len(parts) < locationCollectionParts || len(parts) > locationResourceParts || parts[0] == "" || parts[1] != locationsSeg {
		return locationRoute{}, false
	}

	loc := locationRoute{project: parts[0]}
	if len(parts) == locationResourceParts {
		loc.id = parts[2]
	}

	return loc, true
}

func (h *Handler) serveLocations(w http.ResponseWriter, r *http.Request, rt locationRoute) {
	if h.gcp == nil {
		writeUnsupported(w)
		return
	}

	locations, err := h.gcp.ListSecretLocations(r.Context())
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	all := make([]locationJSON, 0, len(locations))
	for _, l := range locations {
		all = append(all, toLocationJSON(rt.project, l))
	}

	if rt.id != "" {
		writeLocation(w, all, rt.id)
		return
	}

	filter := r.URL.Query().Get("filter")

	all, err = filterLocations(all, filter)
	if err != nil {
		gcprest.WriteError(w, http.StatusBadRequest, "invalidArgument", "invalid filter: "+filter)
		return
	}

	page, err := pagination.PaginateSorted(all,
		func(a, b locationJSON) bool { return a.LocationID < b.LocationID },
		pageToken(r), pageSize(r))
	if err != nil {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "invalid pageToken")
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, listLocationsResponse{Locations: page.Items, NextPageToken: page.NextPageToken})
}

func filterLocations(all []locationJSON, filter string) ([]locationJSON, error) {
	match, err := compileFilter(filter)
	if err != nil {
		return nil, err
	}

	out := make([]locationJSON, 0, len(all))

	for _, l := range all {
		if match(filterItem(l)) {
			out = append(out, l)
		}
	}

	return out, nil
}

func writeLocation(w http.ResponseWriter, all []locationJSON, id string) {
	for _, l := range all {
		if l.LocationID == id {
			gcprest.WriteJSON(w, http.StatusOK, l)
			return
		}
	}

	gcprest.WriteError(w, http.StatusNotFound, "notFound", "location "+id+" not found")
}

func toLocationJSON(project string, l secretsdriver.GCPLocation) locationJSON {
	return locationJSON{
		Name:        "projects/" + project + "/" + locationsSeg + "/" + l.ID,
		LocationID:  l.ID,
		DisplayName: l.DisplayName,
	}
}
