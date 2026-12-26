// Package ucstorage emulates the Databricks Unity Catalog storage/governance
// REST APIs (Metastores, External Locations, Storage Credentials, Volumes)
// served under /api/2.1/unity-catalog/... as a server.Handler. Point the real
// github.com/databricks/databricks-sdk-go WorkspaceClient at a server
// registered with this handler and w.Metastores, w.ExternalLocations,
// w.StorageCredentials, and w.Volumes work end-to-end against an in-memory
// backend.
//
// Covered endpoints:
//
//	POST   /api/2.1/unity-catalog/metastores              create
//	GET    /api/2.1/unity-catalog/metastores              list
//	GET    /api/2.1/unity-catalog/metastores/{id}         get
//	PATCH  /api/2.1/unity-catalog/metastores/{id}         update
//	DELETE /api/2.1/unity-catalog/metastores/{id}         delete
//	GET    /api/2.1/unity-catalog/current-metastore-assignment
//	GET    /api/2.1/unity-catalog/metastore_summary
//	PUT    /api/2.1/unity-catalog/workspaces/{id}/metastore   assign
//	PATCH  /api/2.1/unity-catalog/workspaces/{id}/metastore   update assignment
//	DELETE /api/2.1/unity-catalog/workspaces/{id}/metastore   unassign
//	POST   /api/2.1/unity-catalog/external-locations          create
//	GET    /api/2.1/unity-catalog/external-locations          list
//	GET    /api/2.1/unity-catalog/external-locations/{name}   get
//	PATCH  /api/2.1/unity-catalog/external-locations/{name}   update
//	DELETE /api/2.1/unity-catalog/external-locations/{name}   delete
//	POST   /api/2.1/unity-catalog/storage-credentials         create
//	GET    /api/2.1/unity-catalog/storage-credentials         list
//	GET    /api/2.1/unity-catalog/storage-credentials/{name}  get
//	PATCH  /api/2.1/unity-catalog/storage-credentials/{name}  update
//	DELETE /api/2.1/unity-catalog/storage-credentials/{name}  delete
//	POST   /api/2.1/unity-catalog/volumes                      create
//	GET    /api/2.1/unity-catalog/volumes                      list
//	GET    /api/2.1/unity-catalog/volumes/{full_name}          get
//	PATCH  /api/2.1/unity-catalog/volumes/{full_name}          update
//	DELETE /api/2.1/unity-catalog/volumes/{full_name}          delete
package ucstorage

import (
	"net/http"
	"slices"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const maxBodyBytes = 5 << 20

// Unity Catalog path constants. ucRoot is the segment that precedes the
// per-resource collection segment.
const (
	ucAPI  = "api"
	ucRoot = "unity-catalog"
)

// Resource collection segments claimed by this handler.
const (
	resMetastores         = "metastores"
	resExternalLocations  = "external-locations"
	resStorageCredentials = "storage-credentials"
	resVolumes            = "volumes"
	resCurrentAssignment  = "current-metastore-assignment"
	resMetastoreSummary   = "metastore_summary"
	resWorkspaces         = "workspaces"
)

// subMetastore ends the path of a workspace's metastore assignment,
// workspaces/{workspace_id}/metastore.
const subMetastore = "metastore"

// resources returns the collection segments of the handler.
func resources() []string {
	return []string{
		resMetastores, resExternalLocations, resStorageCredentials, resVolumes,
		resCurrentAssignment, resMetastoreSummary, resWorkspaces,
	}
}

// Segment counts after splitPath. collectionSegs is [api, ver, unity-catalog,
// resource]; itemSegs adds the trailing {id|name|full_name} segment.
const (
	collectionSegs = 4
	itemSegs       = 5
)

// idxRoot, idxResource, and idxItem index splitPath output.
const (
	idxRoot     = 2
	idxResource = 3
	idxItem     = 4
	idxSub      = 5
)

// Databricks error codes.
const (
	codeInvalidParam = "INVALID_PARAMETER_VALUE"
	codeMalformed    = "MALFORMED_REQUEST"
	codeNotFoundPath = "ENDPOINT_NOT_FOUND"
)

// Backend is what the handler needs of the Databricks driver.
type Backend interface {
	driver.Metastores
	driver.UCStorage
}

// Handler serves the Unity Catalog storage and metastore REST API.
type Handler struct {
	dp Backend
}

// New returns a handler backed by dp.
func New(dp Backend) *Handler {
	return &Handler{dp: dp}
}

// claims accepts only /api/{ver}/unity-catalog/{resource}[/...] paths of its
// resources. Catalog/schema/table paths owned by
// the sibling unitycatalog handler are deliberately left unclaimed.
func (*Handler) claims(r *http.Request) bool {
	parts := splitPath(r.URL.Path)
	if len(parts) < collectionSegs || parts[0] != ucAPI || parts[idxRoot] != ucRoot {
		return false
	}

	return slices.Contains(resources(), parts[idxResource])
}

// Routes declares the Unity Catalog storage collections.
func (h *Handler) Routes() []server.Route {
	routes := make([]server.Route, 0, len(resources()))

	for _, res := range resources() {
		routes = append(routes, server.Route{
			Service: "Microsoft.Databricks", DataPlane: scope.DataPlaneDatabricks,
			Match: server.Match{Template: "/" + ucAPI + "/{version}/" + ucRoot + "/" + res + "/**"},
			Owns:  h.claims,
		})
	}

	return server.WithCodec(azurearm.JSONDataPlane(azurearm.DatabricksErrors()), routes)
}

// ServeHTTP routes by resource and by the presence of an item segment.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	r = r.WithContext(databricks.CallerContext(r.Context()))

	parts := splitPath(r.URL.Path)
	if len(parts) < collectionSegs {
		writeError(w, http.StatusNotFound, codeNotFoundPath, "unsupported path")

		return
	}

	item := ""
	if len(parts) >= itemSegs {
		item = parts[idxItem]
	}

	switch parts[idxResource] {
	case resMetastores:
		h.serveMetastores(w, r, item)
	case resExternalLocations:
		h.serveExternalLocations(w, r, item)
	case resStorageCredentials:
		h.serveStorageCredentials(w, r, item)
	case resVolumes:
		h.serveVolumes(w, r, item)
	case resCurrentAssignment, resMetastoreSummary:
		h.serveCurrent(w, r, parts[idxResource])
	case resWorkspaces:
		h.serveAssignment(w, r, item, parts)
	default:
		writeError(w, http.StatusNotFound, codeNotFoundPath, "unknown resource: "+parts[idxResource])
	}
}
