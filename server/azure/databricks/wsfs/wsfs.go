// Package wsfs implements the Databricks Workspace (notebooks/directories)
// data-plane REST API (the /api/2.0/workspace surface) as a server.Handler.
// Point the real
// github.com/databricks/databricks-sdk-go WorkspaceClient at a server.Server
// registered with a Handler from this package and w.Workspace import, export,
// list, mkdirs, delete, and get-status work end-to-end.
//
// Covered endpoints:
//
//	POST /api/2.0/workspace/import
//	GET  /api/2.0/workspace/export
//	GET  /api/2.0/workspace/list
//	POST /api/2.0/workspace/mkdirs
//	POST /api/2.0/workspace/delete
//	GET  /api/2.0/workspace/get-status
package wsfs

import (
	"encoding/json"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const wsfsMaxBodyBytes = 11 << 20

// minPathSegs is the [api, ver, workspace, action] segment count after split.
const minPathSegs = 4

// Handler serves the Databricks workspace filesystem data-plane API.
type Handler struct {
	dp driver.WorkspaceFiles
}

// New returns a workspace handler backed by dp.
func New(dp driver.WorkspaceFiles) *Handler { return &Handler{dp: dp} }

// claims accepts /api/{ver}/workspace/... paths.
func (*Handler) claims(r *http.Request) bool {
	parts := wsfsSplit(r.URL.Path)
	if len(parts) < minPathSegs || parts[0] != "api" {
		return false
	}

	return parts[2] == "workspace"
}

// Routes declares the Workspace API.
func (h *Handler) Routes() []server.Route {
	return server.WithCodec(azurearm.JSONDataPlane(azurearm.DatabricksErrors()), []server.Route{{
		Service: "Microsoft.Databricks", DataPlane: scope.DataPlaneDatabricks,
		Match: server.Match{Template: "/api/{version}/workspace/**"}, Owns: h.claims,
	}})
}

// ServeHTTP routes by the action segment.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	parts := wsfsSplit(r.URL.Path)
	if len(parts) < minPathSegs {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonDatabricksEndpointNotFound, "unsupported path"))

		return
	}

	switch parts[3] {
	case "import":
		h.serveImport(w, r)
	case "export":
		h.serveExport(w, r)
	case "list":
		h.serveList(w, r)
	case "mkdirs":
		h.serveMkdirs(w, r)
	case "delete":
		h.serveDelete(w, r)
	case "get-status":
		h.serveGetStatus(w, r)
	default:
		writeErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonDatabricksEndpointNotFound, "unknown action: "+parts[3]))
	}
}

// wsfsSplit strips surrounding slashes and returns the path segments, keeping
// the leading "api" at index 0 for the route and ServeHTTP guards.
func wsfsSplit(p string) []string {
	trimmed := strings.Trim(p, "/")
	if trimmed == "" {
		return nil
	}

	return strings.Split(trimmed, "/")
}

func wsfsDecode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, wsfsMaxBodyBytes)

	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonDatabricksMalformedRequest, "invalid JSON: "+err.Error()))

		return false
	}

	return true
}

func wsfsJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(v)
}

// wsfsErrorBody is the Databricks error envelope shape.
type wsfsErrorBody struct {
	ErrorCode string `json:"error_code"`
	Message   string `json:"message"`
}

// writeErr writes err as the API answers it.
func writeErr(w http.ResponseWriter, err error) {
	azurearm.WriteJSONDataPlaneCErr(w, azurearm.DatabricksErrors(), err)
}

func wsfsMethodNotAllowed(w http.ResponseWriter) {
	writeErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
}

// normalizePath trims trailing slashes (except for root) so paths compare
// consistently regardless of how the caller spells them.
func normalizePath(p string) string {
	if p == "" {
		return ""
	}

	if p == "/" {
		return "/"
	}

	return strings.TrimRight(p, "/")
}
