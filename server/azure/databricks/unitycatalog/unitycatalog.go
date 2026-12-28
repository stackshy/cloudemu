// Package unitycatalog emulates the Databricks Unity Catalog core REST API
// (the /api/2.1/unity-catalog/{catalogs,schemas,tables} surface served at the
// workspace URL) as a server.Handler. Point the real
// github.com/databricks/databricks-sdk-go WorkspaceClient at a server
// registered with this handler and w.Catalogs, w.Schemas, and w.Tables work
// end-to-end against an in-memory backend.
//
// Covered endpoints:
//
//	POST   /api/2.1/unity-catalog/catalogs              create
//	GET    /api/2.1/unity-catalog/catalogs              list
//	GET    /api/2.1/unity-catalog/catalogs/{name}       get
//	PATCH  /api/2.1/unity-catalog/catalogs/{name}       update
//	DELETE /api/2.1/unity-catalog/catalogs/{name}       delete
//	POST   /api/2.1/unity-catalog/schemas               create
//	GET    /api/2.1/unity-catalog/schemas               list
//	GET    /api/2.1/unity-catalog/schemas/{full_name}   get
//	PATCH  /api/2.1/unity-catalog/schemas/{full_name}   update
//	DELETE /api/2.1/unity-catalog/schemas/{full_name}   delete
//	POST   /api/2.1/unity-catalog/tables                create
//	GET    /api/2.1/unity-catalog/tables                list
//	GET    /api/2.1/unity-catalog/tables/{full_name}    get
//	DELETE /api/2.1/unity-catalog/tables/{full_name}    delete
package unitycatalog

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

// resource path segments under "unity-catalog".
const (
	resCatalogs = "catalogs"
	resSchemas  = "schemas"
	resTables   = "tables"
)

// ucSegs is the [api, ver, unity-catalog, resource] segment count; an item
// path adds the trailing {name}/{full_name} segment for ucItemSegs.
const (
	ucSegs     = 4
	ucItemSegs = 5
	segUnity   = "unity-catalog"
)

// Databricks error codes.
const (
	codeInvalidParam = "INVALID_PARAMETER_VALUE"
	codeMalformed    = "MALFORMED_REQUEST"
	codeNotFoundPath = "ENDPOINT_NOT_FOUND"
)

// Handler serves the Unity Catalog core REST API.
type Handler struct {
	dp driver.UnityCatalogs
}

// New returns a Unity Catalog handler backed by dp.
func New(dp driver.UnityCatalogs) *Handler {
	return &Handler{dp: dp}
}

// claims accepts /api/{ver}/unity-catalog/{catalogs,schemas,tables}/... paths.
// It deliberately does not claim metastores, external-locations,
// storage-credentials, or volumes.
func (*Handler) claims(r *http.Request) bool {
	parts := split(r.URL.Path)
	if len(parts) < ucSegs || parts[0] != "api" || parts[2] != segUnity {
		return false
	}

	switch parts[3] {
	case resCatalogs, resSchemas, resTables:
		return true
	default:
		return false
	}
}

// Routes declares the Unity Catalog catalog, schema and table collections.
func (h *Handler) Routes() []server.Route {
	resources := []string{resCatalogs, resSchemas, resTables}
	routes := make([]server.Route, 0, len(resources))

	for _, res := range resources {
		routes = append(routes, server.Route{
			Service: "Microsoft.Databricks", DataPlane: scope.DataPlaneDatabricks,
			Match: server.Match{Template: "/api/{version}/" + segUnity + "/" + res + "/**"}, Owns: h.claims,
		})
	}

	return server.WithCodec(azurearm.JSONDataPlane(azurearm.DatabricksErrors()), routes)
}

// ServeHTTP routes by the resource segment after "unity-catalog".
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	r = r.WithContext(databricks.CallerContext(r.Context()))

	parts := split(r.URL.Path)
	if len(parts) < ucSegs {
		writeErr(w, http.StatusNotFound, codeNotFoundPath, "unsupported path")

		return
	}

	name := itemName(parts)

	switch parts[3] {
	case resCatalogs:
		h.serveCatalogs(w, r, name)
	case resSchemas:
		h.serveSchemas(w, r, name)
	case resTables:
		h.serveTables(w, r, name)
	default:
		writeErr(w, http.StatusNotFound, codeNotFoundPath, "unknown resource: "+parts[3])
	}
}

// itemName joins any path segments after the resource into a single name,
// preserving dotted full names that were not percent-encoded into one segment.
func itemName(parts []string) string {
	if len(parts) < ucItemSegs {
		return ""
	}

	return strings.Join(parts[4:], "/")
}

// split strips surrounding slashes and returns the path segments, keeping
// "api" at index 0 for the route and ServeHTTP guards.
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
		writeErr(w, http.StatusBadRequest, codeMalformed, "invalid JSON: "+err.Error())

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
	writeErr(w, http.StatusMethodNotAllowed, codeInvalidParam, "method not allowed")
}
