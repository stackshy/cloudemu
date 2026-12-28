// Package scim serves the Databricks workspace SCIM 2.0 identity API: users,
// groups and service principals of a workspace, and its caller.
//
// Covered endpoints (Users, Groups and ServicePrincipals each):
//
//	POST   /api/2.0/preview/scim/v2/{Resource}        create
//	GET    /api/2.0/preview/scim/v2/{Resource}        list (SCIM envelope)
//	GET    /api/2.0/preview/scim/v2/{Resource}/{id}   get
//	PUT    /api/2.0/preview/scim/v2/{Resource}/{id}   update (replace)
//	PATCH  /api/2.0/preview/scim/v2/{Resource}/{id}   patch
//	DELETE /api/2.0/preview/scim/v2/{Resource}/{id}   delete
//
// and GET /api/2.0/preview/scim/v2/Me, the caller.
package scim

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

const attrID = "id"

// SCIM path segment counts after splitPath. A collection path
// (/api/2.0/preview/scim/v2/Users) has collectionSegs segments; an item path
// (/api/2.0/preview/scim/v2/Users/{id}) has itemSegs.
const (
	collectionSegs = 6
	itemSegs       = 7
	previewIdx     = 2
	resourceIdx    = 5
	idIdx          = 6
)

// SCIM resource path segments.
const (
	resUsers             = "Users"
	resGroups            = "Groups"
	resServicePrincipals = "ServicePrincipals"
)

// Databricks/SCIM error codes.
const (
	codeInvalidParam = "INVALID_PARAMETER_VALUE"
	codeMalformed    = "MALFORMED_REQUEST"
	codeNotFoundPath = "ENDPOINT_NOT_FOUND"
	codeInternal     = "INTERNAL_ERROR"
)

// Backend is what the handler needs of the Databricks driver.
type Backend interface {
	driver.CurrentUsers
	driver.Identities
}

// Handler serves the Databricks SCIM identity API.
type Handler struct {
	dp Backend
}

// New returns a handler backed by dp.
func New(dp Backend) *Handler {
	return &Handler{dp: dp}
}

// claims accepts /api/{ver}/preview/scim/v2/... paths.
func (*Handler) claims(r *http.Request) bool {
	parts := splitPath(r.URL.Path)

	return len(parts) >= collectionSegs && parts[0] == "api" && parts[previewIdx] == "preview"
}

// Routes declares the SCIM API.
func (h *Handler) Routes() []server.Route {
	return server.WithCodec(azurearm.JSONDataPlane(azurearm.DatabricksErrors()), []server.Route{{
		Service: "Microsoft.Databricks", DataPlane: scope.DataPlaneDatabricks,
		Match: server.Match{Template: "/api/{version}/preview/**"}, Owns: h.claims,
	}})
}

// ServeHTTP routes by resource and by the presence of an {id} segment.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	parts := splitPath(r.URL.Path)
	if len(parts) < collectionSegs {
		writeError(w, http.StatusNotFound, codeNotFoundPath, "unsupported path")

		return
	}

	var id string
	if len(parts) >= itemSegs {
		id = parts[idIdx]
	}

	kind := kindOf(parts[resourceIdx])

	switch {
	case parts[resourceIdx] == resMe && id == "":
		h.serveMe(w, r)
	case kind == "":
		writeError(w, http.StatusNotFound, codeNotFoundPath, "unknown resource: "+parts[resourceIdx])
	case id == "":
		h.serveCollection(w, r, kind)
	default:
		h.serveItem(w, r, kind, id)
	}
}

// kindOf returns the kind of principal a path segment names, or "".
func kindOf(resource string) driver.PrincipalKind {
	switch resource {
	case resUsers:
		return driver.PrincipalUser
	case resGroups:
		return driver.PrincipalGroup
	case resServicePrincipals:
		return driver.PrincipalServicePrincipal
	default:
		return ""
	}
}

func (h *Handler) serveCollection(w http.ResponseWriter, r *http.Request, kind driver.PrincipalKind) {
	switch r.Method {
	case http.MethodPost:
		var in principalJSON
		if !decode(w, r, &in) {
			return
		}

		// A new user or service principal is active unless the body says no.
		p := in.principal(kind, "", true)
		created, err := h.dp.CreatePrincipal(r.Context(), scope.DataPlaneID(r.Context()), p)
		databricks.Reply(w, created, err, viewPrincipal)
	case http.MethodGet:
		h.list(w, r, kind)
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) serveItem(w http.ResponseWriter, r *http.Request, kind driver.PrincipalKind, id string) {
	ctx := r.Context()

	switch r.Method {
	case http.MethodGet:
		p, err := h.dp.GetPrincipal(ctx, scope.DataPlaneID(ctx), kind, id)
		if err != nil {
			databricks.WriteDataPlaneError(w, err)

			return
		}

		body, err := selected(r, viewPrincipal(p))
		if err != nil {
			writeError(w, http.StatusInternalServerError, codeInternal, err.Error())

			return
		}

		writeJSON(w, body)
	case http.MethodPut:
		var in principalJSON
		if !decode(w, r, &in) {
			return
		}

		p, err := h.dp.ReplacePrincipal(ctx, scope.DataPlaneID(ctx), in.principal(kind, id, false))
		databricks.Reply(w, p, err, viewPrincipal)
	case http.MethodPatch:
		h.patch(w, r, kind, id)
	case http.MethodDelete:
		databricks.ReplyEmpty(w, h.dp.DeletePrincipal(ctx, scope.DataPlaneID(ctx), kind, id))
	default:
		methodNotAllowed(w)
	}
}

// splitPath strips surrounding slashes and returns the path segments.
// Path /api/2.0/preview/scim/v2/Users → [api, 2.0, preview, scim, v2, Users].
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
		writeError(w, http.StatusBadRequest, codeMalformed, "invalid JSON: "+err.Error())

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

func writeError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(errorBody{ErrorCode: code, Message: msg})
}

func methodNotAllowed(w http.ResponseWriter) {
	writeError(w, http.StatusMethodNotAllowed, codeInvalidParam, "method not allowed")
}
