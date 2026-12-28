// Package gitcredentials emulates the Databricks Git Credentials data-plane
// REST API (the /api/2.0/git-credentials surface served at the workspace URL)
// as a server.Handler. Point the real
// github.com/databricks/databricks-sdk-go WorkspaceClient at a server
// registered with this handler and w.GitCredentials Create/Get/List/Update/
// Delete work end-to-end.
//
// Covered endpoints:
//
//	POST   /api/2.0/git-credentials
//	GET    /api/2.0/git-credentials
//	GET    /api/2.0/git-credentials/{credential_id}
//	PATCH  /api/2.0/git-credentials/{credential_id}
//	DELETE /api/2.0/git-credentials/{credential_id}
package gitcredentials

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

const maxBodyBytes = 1 << 20

// resourceSegment is the path segment this handler claims.
const resourceSegment = "git-credentials"

// minResourceSegs is the [api, ver, git-credentials] segment count; a
// credential id, when present, is the 4th segment.
const (
	minResourceSegs = 3
	idSegIndex      = 3
	withIDSegs      = 4
)

const intBase = 10

// Handler serves the Databricks Git Credentials data-plane REST API.
type Handler struct {
	dp driver.GitCredentials
}

// New returns a Git Credentials handler backed by dp.
func New(dp driver.GitCredentials) *Handler { return &Handler{dp: dp} }

// claims accepts /api/{ver}/git-credentials[/...] paths.
func (*Handler) claims(r *http.Request) bool {
	parts := splitPath(r.URL.Path)

	return len(parts) >= minResourceSegs && parts[0] == "api" && parts[2] == resourceSegment
}

// Routes declares the Git credentials API.
func (h *Handler) Routes() []server.Route {
	return server.WithCodec(azurearm.JSONDataPlane(azurearm.DatabricksErrors()), []server.Route{{
		Service: "Microsoft.Databricks", DataPlane: scope.DataPlaneDatabricks,
		Match: server.Match{Template: "/api/{version}/" + resourceSegment + "/**"}, Owns: h.claims,
	}})
}

// ServeHTTP routes by HTTP method and the presence of a {credential_id} segment.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	parts := splitPath(r.URL.Path)
	if len(parts) < minResourceSegs {
		writeErr(w, http.StatusNotFound, "RESOURCE_DOES_NOT_EXIST", "unsupported path")

		return
	}

	if len(parts) >= withIDSegs {
		h.serveByID(w, r, parts[idSegIndex])

		return
	}

	h.serveCollection(w, r)
}

// serveCollection handles the id-less endpoints: POST (create) and GET (list).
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

// serveByID handles the {credential_id} endpoints: GET, PATCH, DELETE.
func (h *Handler) serveByID(w http.ResponseWriter, r *http.Request, idSeg string) {
	id, err := strconv.ParseInt(idSeg, intBase, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_PARAMETER_VALUE", "invalid credential_id: "+idSeg)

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

// createRequest is the Create/Update request body shape. The body also has the
// personal_access_token, which no answer tells and nothing here uses.
type createRequest struct {
	GitProvider string `json:"git_provider"`
	GitUsername string `json:"git_username,omitempty"`
}

func (r createRequest) config() driver.GitCredentialConfig {
	return driver.GitCredentialConfig{Provider: r.GitProvider, Username: r.GitUsername}
}

// credentialResponse is the public view of a credential (token omitted).
type credentialResponse struct {
	CredentialID int64  `json:"credential_id"`
	GitProvider  string `json:"git_provider"`
	GitUsername  string `json:"git_username,omitempty"`
}

// listResponse is the List endpoint body shape.
type listResponse struct {
	Credentials []credentialResponse `json:"credentials,omitempty"`
}

func toResponse(c *driver.GitCredential) credentialResponse {
	return credentialResponse{CredentialID: c.ID, GitProvider: c.Provider, GitUsername: c.Username}
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	var req createRequest
	if !decode(w, r, &req) {
		return
	}

	c, err := h.dp.CreateGitCredential(r.Context(), scope.DataPlaneID(r.Context()), req.config())
	if err != nil {
		databricks.WriteDataPlaneError(w, err)

		return
	}

	writeJSON(w, toResponse(c))
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request, id int64) {
	c, err := h.dp.GetGitCredential(r.Context(), scope.DataPlaneID(r.Context()), id)
	if err != nil {
		databricks.WriteDataPlaneError(w, err)

		return
	}

	writeJSON(w, toResponse(c))
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	creds, err := h.dp.ListGitCredentials(r.Context(), scope.DataPlaneID(r.Context()))
	if err != nil {
		databricks.WriteDataPlaneError(w, err)

		return
	}

	out := make([]credentialResponse, 0, len(creds))
	for i := range creds {
		out = append(out, toResponse(&creds[i]))
	}

	writeJSON(w, listResponse{Credentials: out})
}

func (h *Handler) update(w http.ResponseWriter, r *http.Request, id int64) {
	var req createRequest
	if !decode(w, r, &req) {
		return
	}

	if err := h.dp.UpdateGitCredential(r.Context(), scope.DataPlaneID(r.Context()), id, req.config()); err != nil {
		databricks.WriteDataPlaneError(w, err)

		return
	}

	writeJSON(w, struct{}{})
}

func (h *Handler) delete(w http.ResponseWriter, r *http.Request, id int64) {
	if err := h.dp.DeleteGitCredential(r.Context(), scope.DataPlaneID(r.Context()), id); err != nil {
		databricks.WriteDataPlaneError(w, err)

		return
	}

	writeJSON(w, struct{}{})
}

// splitPath strips surrounding slashes and returns the path segments. Path
// /api/2.0/git-credentials/5 → ["api","2.0","git-credentials","5"].
func splitPath(p string) []string {
	trimmed := strings.Trim(p, "/")
	if trimmed == "" {
		return nil
	}

	return strings.Split(trimmed, "/")
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_PARAMETER_VALUE", "invalid JSON: "+err.Error())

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
