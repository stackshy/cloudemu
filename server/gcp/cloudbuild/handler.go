// Package cloudbuild serves the subset of the Cloud Build v1 REST API required
// by gcloud functions deploy (projects.locations.getDefaultServiceAccount).
package cloudbuild

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

const (
	pathPrefix            = "/v1/projects/"
	locationsSeg          = "locations"
	defaultServiceAcctSeg = "defaultServiceAccount"
	routeParts            = 4 // {project}/locations/{location}/defaultServiceAccount
)

// Handler serves Cloud Build v1 defaultServiceAccount requests.
type Handler struct{}

// New returns a Cloud Build handler.
func New() *Handler {
	return &Handler{}
}

type defaultServiceAccountResponse struct {
	Name                string `json:"name"`
	ServiceAccountEmail string `json:"serviceAccountEmail"`
}

func parseDefaultServiceAccountPath(path string) (project, location string, ok bool) {
	rest, hasPrefix := strings.CutPrefix(path, pathPrefix)
	if !hasPrefix {
		return "", "", false
	}

	parts := strings.Split(rest, "/")
	if len(parts) != routeParts || parts[0] == "" || parts[1] != locationsSeg ||
		parts[2] == "" || parts[3] != defaultServiceAcctSeg {
		return "", "", false
	}

	return parts[0], parts[2], true
}

// Matches claims GET/etc. on /v1/projects/{project}/locations/{location}/defaultServiceAccount.
func (*Handler) Matches(r *http.Request) bool {
	_, _, ok := parseDefaultServiceAccountPath(r.URL.Path)

	return ok
}

// ServeHTTP returns the project's default Cloud Build service account.
func (*Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	project, location, ok := parseDefaultServiceAccountPath(r.URL.Path)
	if !ok {
		gcprest.WriteError(w, http.StatusNotFound, "notFound", "unsupported path")
		return
	}

	if r.Method != http.MethodGet {
		gcprest.WriteError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, defaultServiceAccountResponse{
		Name:                "projects/" + project + "/locations/" + location + "/" + defaultServiceAcctSeg,
		ServiceAccountEmail: "projects/" + project + "/serviceAccounts/" + project + "-compute@developer.gserviceaccount.com",
	})
}
