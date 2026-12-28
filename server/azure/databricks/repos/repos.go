// Package repos implements the Databricks Repos (Git folders) data-plane REST
// API (the /api/2.0/repos surface served at the workspace URL) as a
// server.Handler. Point the real github.com/databricks/databricks-sdk-go
// WorkspaceClient at a server registered with this handler and w.Repos
// Create/Get/List/Update/Delete work end-to-end.
//
// Covered endpoints:
//
//	POST   /api/2.0/repos              create
//	GET    /api/2.0/repos             list
//	GET    /api/2.0/repos/{repo_id}    get
//	PATCH  /api/2.0/repos/{repo_id}    update
//	DELETE /api/2.0/repos/{repo_id}    delete
package repos

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	maxBodyBytes = 5 << 20
	resRepos     = "repos"
	// reposSegs is the [api, ver, repos] segment count; an item path adds
	// the {repo_id} segment for itemSegs.
	reposSegs = 3
	itemSegs  = 4
)

// Handler serves the Databricks Repos data-plane REST API.
type Handler struct {
	dp driver.Repos
}

// New returns a Repos handler backed by dp.
func New(dp driver.Repos) *Handler { return &Handler{dp: dp} }

// claims accepts /api/{ver}/repos and /api/{ver}/repos/{repo_id} paths.
func (*Handler) claims(r *http.Request) bool {
	parts := split(r.URL.Path)

	return len(parts) >= reposSegs && parts[0] == "api" && parts[2] == resRepos
}

// Routes declares the Repos API.
func (h *Handler) Routes() []server.Route {
	return server.WithCodec(azurearm.JSONDataPlane(azurearm.DatabricksErrors()), []server.Route{{
		Service: "Microsoft.Databricks", DataPlane: scope.DataPlaneDatabricks,
		Match: server.Match{Template: "/api/{version}/" + resRepos + "/**"}, Owns: h.claims,
	}})
}

// ServeHTTP routes by method and by the presence of a {repo_id} segment.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	parts := split(r.URL.Path)
	if len(parts) >= itemSegs {
		h.serveItem(w, r, parts[3])

		return
	}

	h.serveCollection(w, r)
}

// serveCollection handles the /api/2.0/repos collection (create and list).
func (h *Handler) serveCollection(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		h.create(w, r)
	case http.MethodGet:
		h.list(w, r)
	default:
		methodNotAllowed(w)
	}
}

// serveItem handles /api/2.0/repos/{repo_id} (get, update, delete).
func (h *Handler) serveItem(w http.ResponseWriter, r *http.Request, idSeg string) {
	id, err := strconv.ParseInt(idSeg, 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_PARAMETER_VALUE", "invalid repo_id: "+idSeg)

		return
	}

	switch r.Method {
	case http.MethodGet:
		h.get(w, r, id)
	case http.MethodPatch:
		h.update(w, r, id)
	case http.MethodDelete:
		h.delete(w, r, id)
	default:
		methodNotAllowed(w)
	}
}

// createRequest is the POST /repos body.
type createRequest struct {
	URL      string `json:"url"`
	Provider string `json:"provider"`
	Path     string `json:"path"`
}

// repoView is the JSON shape returned for a single repo.
type repoView struct {
	ID           int64  `json:"id"`
	URL          string `json:"url"`
	Provider     string `json:"provider"`
	Path         string `json:"path"`
	Branch       string `json:"branch"`
	Tag          string `json:"tag,omitempty"`
	HeadCommitID string `json:"head_commit_id"`
}

// listResponse is the GET /repos body.
type listResponse struct {
	Repos         []repoView `json:"repos"`
	NextPageToken string     `json:"next_page_token,omitempty"`
}

// updateRequest is the PATCH /repos/{repo_id} body.
type updateRequest struct {
	Branch string `json:"branch"`
	Tag    string `json:"tag"`
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	var req createRequest
	if !decode(w, r, &req) {
		return
	}

	repo, err := h.dp.CreateRepo(r.Context(), scope.DataPlaneID(r.Context()),
		driver.RepoConfig{URL: req.URL, Provider: req.Provider, Path: req.Path})
	answer(w, repo, err)
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request, id int64) {
	repo, err := h.dp.GetRepo(r.Context(), scope.DataPlaneID(r.Context()), id)
	answer(w, repo, err)
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	repos, err := h.dp.ListRepos(r.Context(), scope.DataPlaneID(r.Context()))
	if err != nil {
		databricks.WriteDataPlaneError(w, err)

		return
	}

	views := make([]repoView, 0, len(repos))
	for i := range repos {
		views = append(views, view(&repos[i]))
	}

	writeJSON(w, listResponse{Repos: views})
}

func (h *Handler) update(w http.ResponseWriter, r *http.Request, id int64) {
	var req updateRequest
	if !decode(w, r, &req) {
		return
	}

	repo, err := h.dp.UpdateRepo(r.Context(), scope.DataPlaneID(r.Context()), id, driver.RepoRef{Branch: req.Branch, Tag: req.Tag})
	answer(w, repo, err)
}

func (h *Handler) delete(w http.ResponseWriter, r *http.Request, id int64) {
	if err := h.dp.DeleteRepo(r.Context(), scope.DataPlaneID(r.Context()), id); err != nil {
		databricks.WriteDataPlaneError(w, err)

		return
	}

	writeJSON(w, struct{}{})
}

// answer writes repo, or err.
func answer(w http.ResponseWriter, repo *driver.Repo, err error) {
	if err != nil {
		databricks.WriteDataPlaneError(w, err)

		return
	}

	writeJSON(w, view(repo))
}

func view(r *driver.Repo) repoView {
	return repoView{
		ID: r.ID, URL: r.URL, Provider: r.Provider, Path: r.Path,
		Branch: r.Branch, Tag: r.Tag, HeadCommitID: r.HeadCommit,
	}
}

// split strips the leading "/api/" prefix slashes and returns the path
// segments, keeping "api" at index 0 for the route and ServeHTTP guards.
func split(p string) []string {
	trimmed := strings.Trim(p, "/")
	if trimmed == "" {
		return nil
	}

	return strings.Split(trimmed, "/")
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, "MALFORMED_REQUEST", "invalid JSON: "+err.Error())

		return false
	}

	return true
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(v)
}

// errorBody is the Databricks error envelope shape.
type errorBody struct {
	ErrorCode string `json:"error_code"`
	Message   string `json:"message"`
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(errorBody{ErrorCode: code, Message: msg})
}

func methodNotAllowed(w http.ResponseWriter) {
	writeErr(w, http.StatusMethodNotAllowed, "INVALID_PARAMETER_VALUE", "method not allowed")
}
