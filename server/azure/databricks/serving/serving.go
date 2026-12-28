// Package serving implements the Databricks Serving Endpoints data-plane REST
// API (the /api/2.0/serving-endpoints surface served at the workspace URL) as a
// server.Handler. Point the real github.com/databricks/databricks-sdk-go
// WorkspaceClient at a server registered with a Handler from New and
// w.ServingEndpoints Create/Get/List/UpdateConfig/Delete work end-to-end
// against an in-memory backend.
//
// Covered endpoints:
//
//	POST   /api/2.0/serving-endpoints                create
//	GET    /api/2.0/serving-endpoints                list
//	GET    /api/2.0/serving-endpoints/{name}         get
//	PUT    /api/2.0/serving-endpoints/{name}/config  update config
//	PATCH  /api/2.0/serving-endpoints/{name}/tags    add and delete tags
//	DELETE /api/2.0/serving-endpoints/{name}         delete
//
// Create and UpdateConfig return an LRO waiter that polls Get until the
// endpoint's config_update state reaches NOT_UPDATING; this backend reports
// endpoints as terminal (config_update NOT_UPDATING, ready READY) so the waiter
// resolves on the first poll.
package serving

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

const resServingEndpoints = "serving-endpoints"

// Path segment positions after splitting on "/".
const (
	idxAPI      = 0
	idxResource = 2
	idxName     = 3
	idxAction   = 4
)

// collectionSegs is the [api, ver, serving-endpoints] segment count; an item
// path adds the {name} segment for itemSegs.
const (
	collectionSegs = 3
	itemSegs       = 4
)

// The /{name}/{action} sub-route segments.
const (
	actionConfig = "config"
	actionTags   = "tags"
)

// Handler serves the Databricks Serving Endpoints data-plane REST API.
type Handler struct {
	dp driver.ServingEndpoints
}

// New returns a handler backed by dp.
func New(dp driver.ServingEndpoints) *Handler {
	return &Handler{dp: dp}
}

// claims accepts paths whose 3rd segment is "serving-endpoints".
func (*Handler) claims(r *http.Request) bool {
	parts := splitPath(r.URL.Path)

	return len(parts) >= collectionSegs && parts[idxAPI] == "api" && parts[idxResource] == resServingEndpoints
}

// Routes declares the serving endpoints API.
func (h *Handler) Routes() []server.Route {
	return server.WithCodec(azurearm.JSONDataPlane(azurearm.DatabricksErrors()), []server.Route{{
		Service: "Microsoft.Databricks", DataPlane: scope.DataPlaneDatabricks,
		Match: server.Match{Template: "/api/{version}/" + resServingEndpoints + "/**"}, Owns: h.claims,
	}})
}

// ServeHTTP routes by path shape: collection (create/list), item (get/delete),
// or item action (/{name}/{action}).
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	parts := splitPath(r.URL.Path)
	if len(parts) < collectionSegs {
		writeErr(w, http.StatusNotFound, "RESOURCE_DOES_NOT_EXIST", "unsupported path")

		return
	}

	switch len(parts) {
	case collectionSegs:
		h.serveCollection(w, r)
	case itemSegs:
		h.serveItem(w, r, parts[idxName])
	default:
		h.serveItemAction(w, r, parts[idxName], parts[idxAction])
	}
}

// serveCollection handles /api/2.0/serving-endpoints (POST create, GET list).
func (h *Handler) serveCollection(w http.ResponseWriter, r *http.Request) {
	ctx := databricks.CallerContext(r.Context())

	switch r.Method {
	case http.MethodPost:
		var in createRequest
		if !decode(w, r, &in) {
			return
		}

		ep, err := h.dp.CreateServingEndpoint(ctx, scope.DataPlaneID(ctx), in.config())
		databricks.Reply(w, ep, err, viewDetailed)
	case http.MethodGet:
		list, err := h.dp.ListServingEndpoints(ctx, scope.DataPlaneID(ctx))
		databricks.Reply(w, list, err, func(in []driver.ServingEndpoint) listResponse {
			return listResponse{Endpoints: databricks.Views(in, viewSummary)}
		})
	default:
		methodNotAllowed(w)
	}
}

// serveItem handles /api/2.0/serving-endpoints/{name} (GET get, DELETE delete).
func (h *Handler) serveItem(w http.ResponseWriter, r *http.Request, name string) {
	ctx := r.Context()

	switch r.Method {
	case http.MethodGet:
		ep, err := h.dp.GetServingEndpoint(ctx, scope.DataPlaneID(ctx), name)
		databricks.Reply(w, ep, err, viewDetailed)
	case http.MethodDelete:
		databricks.ReplyEmpty(w, h.dp.DeleteServingEndpoint(ctx, scope.DataPlaneID(ctx), name))
	default:
		methodNotAllowed(w)
	}
}

// serveItemAction handles /api/2.0/serving-endpoints/{name}/{config,tags}.
func (h *Handler) serveItemAction(w http.ResponseWriter, r *http.Request, name, action string) {
	switch action {
	case actionConfig:
		h.updateConfig(w, r, name)
	case actionTags:
		h.patchTags(w, r, name)
	default:
		writeErr(w, http.StatusNotFound, "RESOURCE_DOES_NOT_EXIST", "unknown action: "+action)
	}
}

func (h *Handler) updateConfig(w http.ResponseWriter, r *http.Request, name string) {
	if r.Method != http.MethodPut {
		methodNotAllowed(w)

		return
	}

	var in configJSON
	if !decode(w, r, &in) {
		return
	}

	ctx := r.Context()
	ep, err := h.dp.UpdateServingConfig(ctx, scope.DataPlaneID(ctx), name, in.config())
	databricks.Reply(w, ep, err, viewDetailed)
}

func (h *Handler) patchTags(w http.ResponseWriter, r *http.Request, name string) {
	if r.Method != http.MethodPatch {
		methodNotAllowed(w)

		return
	}

	var in patchTagsRequest
	if !decode(w, r, &in) {
		return
	}

	ctx := r.Context()
	tags, err := h.dp.PatchServingTags(ctx, scope.DataPlaneID(ctx), name, tagsOf(in.Add), in.Delete)
	databricks.Reply(w, tags, err, func(tags []driver.ServingTag) tagsResponse { return tagsResponse{Tags: viewTags(tags)} })
}

// splitPath strips the leading/trailing "/" and returns the path segments,
// keeping "api" at index 0 for the route and ServeHTTP guards.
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
