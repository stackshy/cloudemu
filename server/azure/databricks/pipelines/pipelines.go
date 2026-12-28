// Package pipelines implements the Databricks Pipelines (Delta Live Tables)
// data-plane REST API (the /api/2.0/pipelines surface) as a server.Handler.
// Point the real github.com/databricks/databricks-sdk-go WorkspaceClient at a
// server registered with a Handler from New and w.Pipelines works end-to-end
// against an in-memory backend.
//
// Covered endpoints:
//
//	POST   /api/2.0/pipelines
//	GET    /api/2.0/pipelines
//	GET    /api/2.0/pipelines/{id}
//	PUT    /api/2.0/pipelines/{id}
//	DELETE /api/2.0/pipelines/{id}
//	POST   /api/2.0/pipelines/{id}/updates
//	POST   /api/2.0/pipelines/{id}/stop
package pipelines

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const maxBodyBytes = 5 << 20

// Path segment positions after splitting on "/" ([api, ver, pipelines, id, act]).
const (
	idxAPI      = 0
	idxResource = 2
	idxID       = 3
	idxAction   = 4
)

// minMatchSegs is the [api, ver, pipelines] segment count routing needs.
const minMatchSegs = 3

const actionUpdates = "updates"
const actionStop = "stop"

// Names of the id of a pipeline, in a spec and outside of it.
const (
	fieldID         = "id"
	fieldPipelineID = "pipeline_id"
)

// Handler serves the Databricks Pipelines data-plane REST API.
type Handler struct {
	dp driver.Pipelines
}

// New returns a handler backed by dp.
func New(dp driver.Pipelines) *Handler {
	return &Handler{dp: dp}
}

// claims accepts /api/{ver}/pipelines/... paths.
func (*Handler) claims(r *http.Request) bool {
	parts := splitPath(r.URL.Path)
	if len(parts) < minMatchSegs || parts[idxAPI] != "api" {
		return false
	}

	return parts[idxResource] == "pipelines"
}

// Routes declares the Pipelines API.
func (h *Handler) Routes() []server.Route {
	return server.WithCodec(azurearm.JSONDataPlane(azurearm.DatabricksErrors()), []server.Route{{
		Service: "Microsoft.Databricks", DataPlane: scope.DataPlaneDatabricks,
		Match: server.Match{Template: "/api/{version}/pipelines/**"}, Owns: h.claims,
	}})
}

// ServeHTTP routes by path shape: collection (create/list) vs. item (get/
// update/delete) vs. item action (updates/stop).
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	parts := splitPath(r.URL.Path)
	if len(parts) < minMatchSegs {
		writeErr(w, http.StatusNotFound, "RESOURCE_DOES_NOT_EXIST", "unsupported path")

		return
	}

	if len(parts) == minMatchSegs {
		h.serveCollection(w, r)

		return
	}

	h.serveItem(w, r, parts)
}

// serveCollection handles /api/2.0/pipelines (POST create, GET list).
func (h *Handler) serveCollection(w http.ResponseWriter, r *http.Request) {
	ctx := databricks.CallerContext(r.Context())

	switch r.Method {
	case http.MethodPost:
		spec, ok := decodeSpec(w, r)
		if !ok {
			return
		}

		p, err := h.dp.CreatePipeline(ctx, scope.DataPlaneID(ctx), spec)
		databricks.Reply(w, p, err, func(p *driver.Pipeline) map[string]string { return map[string]string{fieldPipelineID: p.ID} })
	case http.MethodGet:
		list, err := h.dp.ListPipelines(ctx, scope.DataPlaneID(ctx))
		databricks.Reply(w, list, err, func(in []driver.Pipeline) listResponse {
			return listResponse{Statuses: databricks.Views(in, viewStatus)}
		})
	default:
		methodNotAllowed(w)
	}
}

// serveItem handles /api/2.0/pipelines/{id}[/{action}].
func (h *Handler) serveItem(w http.ResponseWriter, r *http.Request, parts []string) {
	id := parts[idxID]

	if len(parts) > idxAction {
		h.serveItemAction(w, r, id, parts[idxAction])

		return
	}

	ctx := r.Context()

	switch r.Method {
	case http.MethodGet:
		p, err := h.dp.GetPipeline(ctx, scope.DataPlaneID(ctx), id)
		databricks.Reply(w, p, err, viewPipeline)
	case http.MethodPut:
		spec, ok := decodeSpec(w, r)
		if !ok {
			return
		}

		databricks.ReplyEmpty(w, h.dp.EditPipeline(ctx, scope.DataPlaneID(ctx), id, spec))
	case http.MethodDelete:
		databricks.ReplyEmpty(w, h.dp.DeletePipeline(ctx, scope.DataPlaneID(ctx), id))
	default:
		methodNotAllowed(w)
	}
}

// serveItemAction handles the /{id}/{updates,stop} sub-routes.
func (h *Handler) serveItemAction(w http.ResponseWriter, r *http.Request, id, action string) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)

		return
	}

	ctx := r.Context()

	switch action {
	case actionUpdates:
		u, err := h.dp.StartPipelineUpdate(ctx, scope.DataPlaneID(ctx), id)
		databricks.Reply(w, u, err, func(u *driver.PipelineUpdate) map[string]string { return map[string]string{"update_id": u.ID} })
	case actionStop:
		databricks.ReplyEmpty(w, h.dp.StopPipeline(ctx, scope.DataPlaneID(ctx), id))
	default:
		writeErr(w, http.StatusNotFound, "RESOURCE_DOES_NOT_EXIST", "unknown action: "+action)
	}
}

// splitPath strips the leading/trailing "/" and returns the path segments.
func splitPath(path string) []string {
	trimmed := strings.Trim(path, "/")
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
