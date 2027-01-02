package memorystore

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
)

const locationMetadataType = "type.googleapis.com/google.cloud.redis.v1.LocationMetadata"

type locationJSON struct {
	Name       string               `json:"name"`
	LocationID string               `json:"locationId"`
	Metadata   locationMetadataJSON `json:"metadata"`
}

type locationMetadataJSON struct {
	Type           string              `json:"@type"`
	AvailableZones map[string]struct{} `json:"availableZones"`
}

type listLocationsResponse struct {
	Locations     []locationJSON `json:"locations"`
	NextPageToken string         `json:"nextPageToken,omitempty"`
}

// parseLocationsPath splits /v1/projects/{p}/locations[/{l}].
func parseLocationsPath(urlPath string) (project, location string, ok bool) {
	rest, ok := strings.CutPrefix(urlPath, pathPrefix)
	if !ok || strings.Contains(rest, ":") {
		return "", "", false
	}

	parts := strings.Split(rest, "/")

	switch {
	case len(parts) == 2 && parts[0] != "" && parts[1] == locationsSeg:
		return parts[0], "", true
	case len(parts) == 3 && parts[0] != "" && parts[1] == locationsSeg && parts[2] != "":
		return parts[0], parts[2], true
	default:
		return "", "", false
	}
}

// claimsLocations accepts the locations paths. Other services serve them too,
// so on a shared server the list needs the Redis host hint. A single location
// is also served without one, as far as no earlier service claims it.
func (h *Handler) claimsLocations(r *http.Request) bool {
	_, location, ok := parseLocationsPath(r.URL.Path)
	if !ok || r.Method != http.MethodGet {
		return false
	}

	if !h.shared || sharedpath.Is(r, sharedpath.Redis) || strings.Contains(r.UserAgent(), "gcloud.redis.") {
		return true
	}

	return location != "" && sharedpath.API(r) == "" && !sharedpath.IsZone(location)
}

// serveLocations handles locations.list and locations.get.
func (h *Handler) serveLocations(w http.ResponseWriter, r *http.Request, project, location string) {
	backend, ok := h.cache.(cachedriver.RedisLocations)
	if !ok {
		writeUnsupported(w)
		return
	}

	if location != "" {
		loc, err := backend.GetRedisLocation(r.Context(), location)
		if err != nil {
			gcprest.WriteCErr(w, err)
			return
		}

		gcprest.WriteJSON(w, http.StatusOK, toLocationJSON(project, loc))

		return
	}

	locations, err := backend.ListRedisLocations(r.Context())
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	size, err := pagination.ParseSize(r.URL.Query().Get("pageSize"))
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	page, err := pagination.KeyedPage(locations,
		func(l cachedriver.RedisLocation) []string { return []string{l.ID} }, pagination.Ascending,
		r.URL.Query().Get("pageToken"), size)
	if err != nil {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "invalid pageToken"))
		return
	}

	out := listLocationsResponse{Locations: make([]locationJSON, len(page.Items)), NextPageToken: page.NextPageToken}
	for i := range page.Items {
		out.Locations[i] = toLocationJSON(project, &page.Items[i])
	}

	gcprest.WriteJSON(w, http.StatusOK, out)
}

func toLocationJSON(project string, l *cachedriver.RedisLocation) locationJSON {
	zones := make(map[string]struct{}, len(l.Zones))
	for _, zone := range l.Zones {
		zones[zone] = struct{}{}
	}

	return locationJSON{
		Name:       "projects/" + project + "/locations/" + l.ID,
		LocationID: l.ID,
		Metadata:   locationMetadataJSON{Type: locationMetadataType, AvailableZones: zones},
	}
}
