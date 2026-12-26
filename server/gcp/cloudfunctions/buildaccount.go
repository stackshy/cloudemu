package cloudfunctions

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

const (
	defaultServiceAcctSeg   = "defaultServiceAccount"
	defaultServiceAcctParts = 4 // {project}/locations/{location}/defaultServiceAccount
)

// BuildAccountHandler serves the one Cloud Build v1 method that gcloud functions
// deploy calls before it creates a function: getDefaultServiceAccount.
type BuildAccountHandler struct {
	projectNumber func(project string) string
}

// NewBuildAccountHandler returns the handler. projectNumber returns the project
// number of a project ID, which names the project's default service account.
func NewBuildAccountHandler(projectNumber func(project string) string) *BuildAccountHandler {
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

// Matches claims GET/etc. on /v1/projects/{project}/locations/{location}/defaultServiceAccount.
func (*BuildAccountHandler) Matches(r *http.Request) bool {
	_, _, ok := parseDefaultServiceAccountPath(r.URL.Path)

	return ok
}

// ServeHTTP returns the project's default Cloud Build service account.
func (h *BuildAccountHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	project, location, ok := parseDefaultServiceAccountPath(r.URL.Path)
	if !ok {
		gcprest.WriteError(w, http.StatusNotFound, "notFound", "unsupported path")
		return
	}

	if r.Method != http.MethodGet {
		gcprest.WriteError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
		return
	}

	number := project
	if !isProjectNumber(project) {
		number = h.projectNumber(project)
	}

	gcprest.WriteJSON(w, http.StatusOK, defaultServiceAccountResponse{
		Name:                "projects/" + project + "/locations/" + location + "/" + defaultServiceAcctSeg,
		ServiceAccountEmail: "projects/" + project + "/serviceAccounts/" + number + "-compute@developer.gserviceaccount.com",
	})
}

// isProjectNumber reports whether project is a project number: a project ID
// starts with a letter.
func isProjectNumber(project string) bool {
	return strings.Trim(project, "0123456789") == ""
}
