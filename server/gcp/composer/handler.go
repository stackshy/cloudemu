// Package composer implements the Google Cloud Composer environment control
// plane (composer.googleapis.com/v1) as a server.Handler. Real
// google.golang.org/api/composer/v1 clients, gcloud, and the Terraform google
// provider's google_composer_environment resource hit this handler unchanged.
//
// Coverage (environment control plane only):
//
//	POST   /v1/projects/{p}/locations/{l}/environments        : CreateEnvironment (LRO)
//	GET    /v1/projects/{p}/locations/{l}/environments        : ListEnvironments
//	GET    /v1/projects/{p}/locations/{l}/environments/{e}    : GetEnvironment
//	PATCH  /v1/projects/{p}/locations/{l}/environments/{e}    : UpdateEnvironment (LRO, updateMask query param)
//	DELETE /v1/projects/{p}/locations/{l}/environments/{e}    : DeleteEnvironment (LRO)
//	GET    /v1/projects/{p}/locations/{l}/operations/{op}     : Operations.Get (shared poller)
//
// Every mutating RPC returns a google.longrunning.Operation with done=true and
// the resulting environment embedded in `response`, and a created environment is
// RUNNING immediately with every computed output field populated, so an SDK or
// Terraform LRO wait terminates on the first poll instead of hanging.
//
// Location-scoped operations: Composer's operations live under
// /v1/projects/{p}/locations/{l}/operations, the same space the shared GCP LRO
// poller owns. This handler never claims them. The environments resource-type
// guard keeps this handler disjoint from every other /v1/projects/ handler
// (Memorystore/Filestore's instances, GKE's clusters, Cloud Functions'
// functions, …).
package composer

import (
	"net/http"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	cdriver "github.com/stackshy/cloudemu/v2/services/composer/driver"
)

const (
	pathPrefix       = "/v1/projects/"
	projectsSeg      = "projects"
	locationsSeg     = "locations"
	environmentsSeg  = "environments"
	minResourceParts = 4 // [projects, {p}, locations, {l}]
	itemParts        = 2 // [resource, {name}]
)

// Handler serves composer.googleapis.com v1 requests against a composer driver.
type Handler struct {
	db cdriver.Composer
}

// New returns a Composer handler backed by db.
func New(db cdriver.Composer) *Handler { return &Handler{db: db} }

// route holds the parsed components of a Composer v1 path.
type route struct {
	project  string
	location string
	resource string // "environments"
	name     string // environment id; empty for the collection
}

// parseRoute extracts the components of a Composer v1 path. It recognizes only
// the environments resource under a locations scope.
func parseRoute(urlPath string) (route, bool) {
	if !strings.HasPrefix(urlPath, pathPrefix) {
		return route{}, false
	}

	parts := strings.Split(strings.TrimPrefix(urlPath, "/v1/"), "/")
	if len(parts) < minResourceParts || parts[0] != projectsSeg || parts[2] != locationsSeg {
		return route{}, false
	}

	rt := route{project: parts[1], location: parts[3]}

	rest := parts[minResourceParts:]
	if len(rest) == 0 || len(rest) > itemParts {
		return route{}, false
	}

	rt.resource = rest[0]
	if rt.resource != environmentsSeg && rt.resource != imageVersionsSeg {
		return route{}, false
	}

	if len(rest) == itemParts {
		rt.name = rest[1]
	}

	return rt, true
}

// serviceLabel is the googleapis host label of the API.
const serviceLabel = "composer"

// claims accepts /v1/projects/{p}/locations/{l}/environments[/…] paths. The
// environments guard keeps it disjoint from the other /v1/projects/ handlers
// (functions, clusters, instances, secrets, …). The shared poller
// (server/gcp/lro) serves the operations.
func (*Handler) claims(r *http.Request) bool {
	_, ok := parseRoute(r.URL.Path)

	return ok
}

// Routes declares the environments.
func (h *Handler) Routes() []server.Route {
	return server.WithCodec(gcprest.OnePlatform, append(sharedpath.LocationRoutes(serviceLabel, h.claims, environmentsSeg, imageVersionsSeg),
		sharedpath.LocationOperations().Choose(serviceLabel, h.claims),
	))
}

// ServeHTTP routes on the parsed path and method.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rt, ok := parseRoute(r.URL.Path)
	if !ok {
		gcprest.WriteCErr(w, cerrors.New(cerrors.NotFound, "unrecognized Composer path"))
		return
	}

	switch rt.resource {
	case environmentsSeg:
		h.serveEnvironments(w, r, rt)
	case imageVersionsSeg:
		h.serveImageVersions(w, r, rt)
	default:
		gcprest.WriteCErr(w, cerrors.New(cerrors.NotFound, "unsupported resource: "+rt.resource))
	}
}

func (h *Handler) serveEnvironments(w http.ResponseWriter, r *http.Request, rt route) {
	if rt.name == "" {
		switch r.Method {
		case http.MethodPost:
			h.createEnvironment(w, r, rt)
		case http.MethodGet:
			h.listEnvironments(w, r, rt)
		default:
			writeMethodNotAllowed(w)
		}

		return
	}

	switch r.Method {
	case http.MethodGet:
		h.getEnvironment(w, r, rt)
	case http.MethodPatch:
		h.patchEnvironment(w, r, rt)
	case http.MethodDelete:
		h.deleteEnvironment(w, r, rt)
	default:
		writeMethodNotAllowed(w)
	}
}

// environmentResourceName builds the full environment resource name.
func environmentResourceName(project, location, id string) string {
	return "projects/" + project + "/locations/" + location + "/environments/" + id
}

// formatTime renders t as RFC3339Nano; a zero time renders as the empty string.
func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}

	return t.UTC().Format(time.RFC3339Nano)
}

func writeMethodNotAllowed(w http.ResponseWriter) {
	gcprest.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, gcprest.ReasonMethodNotAllowed, "method not allowed"))
}
