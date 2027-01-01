package cloudfunctions

import (
	"context"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

const (
	defaultServiceAcctSeg   = "defaultServiceAccount"
	defaultServiceAcctParts = 4 // {project}/locations/{location}/defaultServiceAccount
)

// BuildAccountHandler serves the one Cloud Build v1 method that gcloud functions
// deploy calls before it creates a function: getDefaultServiceAccount.
type BuildAccountHandler struct {
	projectNumber func(ctx context.Context, project string) string
}

// NewBuildAccountHandler returns the handler. projectNumber returns the project
// number of a project ID, which names the project's default service account.
func NewBuildAccountHandler(projectNumber func(ctx context.Context, project string) string) *BuildAccountHandler {
	return &BuildAccountHandler{projectNumber: projectNumber}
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
	if len(parts) != defaultServiceAcctParts || parts[0] == "" || parts[1] != locationsSeg ||
		parts[2] == "" || parts[3] != defaultServiceAcctSeg {
		return "", "", false
	}

	return parts[0], parts[2], true
}

// Routes declares the one method of Cloud Build that is served. It is part of
// the Cloud Functions deploy, so it counts as that API: Cloud Build itself is
// not served.
func (*BuildAccountHandler) Routes() []server.Route {
	return server.WithCodec(gcprest.OnePlatform, []server.Route{{
		Service: serviceLabel,
		Match:   server.Match{Template: "/v1/projects/{project}/locations/{location}/" + defaultServiceAcctSeg},
	}})
}

// ServeHTTP returns the project's default Cloud Build service account.
func (h *BuildAccountHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	project, location, ok := parseDefaultServiceAccountPath(r.URL.Path)
	if !ok {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "unsupported path")
		return
	}

	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}

	number := project
	if !isProjectNumber(project) {
		number = h.projectNumber(r.Context(), project)
	}

	writeJSON(w, http.StatusOK, defaultServiceAccountResponse{
		Name:                "projects/" + project + "/locations/" + location + "/" + defaultServiceAcctSeg,
		ServiceAccountEmail: "projects/" + project + "/serviceAccounts/" + number + "-compute@developer.gserviceaccount.com",
	})
}

// isProjectNumber reports whether project is a project number: a project ID
// starts with a letter.
func isProjectNumber(project string) bool {
	return strings.Trim(project, "0123456789") == ""
}
