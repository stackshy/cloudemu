// Package metastore implements the Google Dataproc Metastore control plane
// (metastore.googleapis.com/v1) as a server.Handler. Real
// google.golang.org/api/metastore/v1 clients, gcloud, and the Terraform google
// provider's google_dataproc_metastore_service resource hit this handler
// unchanged.
//
// Coverage (metastore service control plane):
//
//	POST   /v1/…/services?serviceId=      : CreateService (LRO)
//	GET    /v1/…/services                 : ListServices
//	GET    /v1/…/services/{id}            : GetService
//	PATCH  /v1/…/services/{id}?updateMask= : PatchService (LRO)
//	DELETE /v1/…/services/{id}            : DeleteService (LRO)
//	GET    /v1/…/operations/{op}          : Operations.Get (shared poller)
//
// Every mutating RPC returns a google.longrunning.Operation with done=true and
// the resulting service embedded in `response` as an Any typed
// type.googleapis.com/google.cloud.metastore.v1.Service, so an SDK or Terraform
// LRO wait terminates on the first poll instead of hanging.
//
// Location-scoped operations: a service's operations live under
// /v1/projects/{p}/locations/{l}/operations, the same space the shared GCP LRO
// poller owns. This handler never claims them. The services resource-type
// guard keeps this handler disjoint from every other /v1/projects/ handler
// (Composer's environments, Datastream's streams, Certificate Manager's
// certificates, Service Directory's namespaces, VPC Access's connectors, …).
package metastore

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	msdriver "github.com/stackshy/cloudemu/v2/services/metastore/driver"
)

const (
	pathPrefix       = "/v1/projects/"
	projectsSeg      = "projects"
	locationsSeg     = "locations"
	servicesColl     = "services"
	serviceIDParam   = "serviceId"
	minResourceParts = 4 // [projects, {p}, locations, {l}]
	itemParts        = 2 // [resource, {name}]

	// minComputedFields is the extra map capacity reserved for the injected
	// computed output fields (name, createTime, updateTime).
	minComputedFields = 3

	serviceTypeURL = "type.googleapis.com/google.cloud.metastore.v1.Service"
)

// Handler serves metastore.googleapis.com v1 requests against a Metastore driver.
type Handler struct {
	db msdriver.Metastore
}

// New returns a Dataproc Metastore handler backed by db.
func New(db msdriver.Metastore) *Handler { return &Handler{db: db} }

// route holds the parsed components of a Dataproc Metastore v1 path.
type route struct {
	project  string
	location string
	resource string // "services"
	name     string // service id; empty for the collection
}

// parseRoute extracts the components of a Dataproc Metastore v1 path. It
// recognizes only the services resource under a locations scope.
func parseRoute(urlPath string) (route, bool) {
	if !strings.HasPrefix(urlPath, pathPrefix) {
		return route{}, false
	}

	parts := strings.Split(strings.TrimPrefix(urlPath, "/v1/"), "/")
	if len(parts) < minResourceParts || parts[0] != projectsSeg || parts[2] != locationsSeg {
		return route{}, false
	}

	rest := parts[minResourceParts:]
	if len(rest) == 0 || len(rest) > itemParts || !knownResource(rest[0]) {
		return route{}, false
	}

	rt := route{project: parts[1], location: parts[3], resource: rest[0]}
	if len(rest) == itemParts {
		rt.name = rest[1]
	}

	return rt, true
}

// knownResource reports whether seg is a resource collection this handler
// serves.
func knownResource(seg string) bool {
	return seg == servicesColl
}

// claims accepts /v1/projects/{p}/locations/{l}/services[/…] paths. The
// resource-segment guard keeps it disjoint from the other /v1/projects/
// handlers. The shared poller (server/gcp/lro) serves the operations.
func (*Handler) claims(r *http.Request) bool {
	_, ok := parseRoute(r.URL.Path)

	return ok
}

// Routes declares the services, shared with other services.
func (h *Handler) Routes() []server.Route {
	return server.WithCodec(gcprest.OnePlatform, []server.Route{
		sharedpath.Shared(servicesColl).Choose(sharedpath.Metastore, h.claims),
		sharedpath.LocationOperations().Choose(sharedpath.Metastore, h.claims),
	})
}

// ServeHTTP routes on the parsed path and method.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rt, ok := parseRoute(r.URL.Path)
	if !ok {
		gcprest.WriteCErr(w, cerrors.New(cerrors.NotFound, "unrecognized Dataproc Metastore path"))
		return
	}

	if rt.name == "" {
		h.serveCollection(w, r, rt)
		return
	}

	h.serveItem(w, r, rt)
}

// serveCollection dispatches collection-level requests (create, list).
func (h *Handler) serveCollection(w http.ResponseWriter, r *http.Request, rt route) {
	switch r.Method {
	case http.MethodPost:
		h.createService(w, r, rt)
	case http.MethodGet:
		h.listServices(w, r, rt)
	default:
		writeMethodNotAllowed(w)
	}
}

// serveItem dispatches item-level requests (get, patch, delete).
func (h *Handler) serveItem(w http.ResponseWriter, r *http.Request, rt route) {
	switch r.Method {
	case http.MethodGet:
		h.getService(w, r, rt)
	case http.MethodPatch:
		h.patchService(w, r, rt)
	case http.MethodDelete:
		h.deleteService(w, r, rt)
	default:
		writeMethodNotAllowed(w)
	}
}

// resourceName builds the full service resource name.
func resourceName(project, location, id string) string {
	return "projects/" + project + "/locations/" + location + "/" + servicesColl + "/" + id
}

func writeMethodNotAllowed(w http.ResponseWriter) {
	gcprest.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, gcprest.ReasonMethodNotAllowed, "method not allowed"))
}
