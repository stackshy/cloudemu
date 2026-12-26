// Package memorystore implements the GCP Memorystore for Redis
// (redis.googleapis.com) v1 REST API as a server.Handler. Real
// google.golang.org/api/redis/v1 clients pointed at this server manage Redis
// instances end-to-end against the shared cache driver's cluster control plane.
//
// Coverage (v1 REST):
//
//	POST   /v1/projects/{p}/locations/{l}/instances?instanceId={i}  : Create (LRO)
//	GET    /v1/projects/{p}/locations/{l}/instances/{i}             : Get
//	GET    /v1/projects/{p}/locations/{l}/instances                 : List
//	PATCH  /v1/projects/{p}/locations/{l}/instances/{i}             : Update (LRO)
//	DELETE /v1/projects/{p}/locations/{l}/instances/{i}             : Delete (LRO)
//	POST   .../instances/{i}:upgrade|failover|export|import|rescheduleMaintenance (LRO)
//	GET    .../instances/{i}/authString                             : GetAuthString
//	GET    /v1/projects/{p}/locations/{l}/operations/{op}           : Operations.Get
//
// Mutating ops return a google.longrunning.Operation with done=true so SDK
// pollers terminate on the first response. The operation's `response` carries
// the Instance (Create) or an empty object (Delete).
//
// Matches claims /v1/projects/{p}/locations/{l}/{instances|operations}/..., a
// distinct sub-path within the /v1/projects/ family used by Firestore, IAM,
// Secret Manager, etc. Its {instances|operations} guard is disjoint from those
// (Cloud Functions uses functions/, GKE uses clusters/, …), so registration
// order relative to them is unconstrained. Registered before the permissive
// Firestore / GCS fallbacks so its paths aren't swallowed.
//
// Only the instance control plane is mapped: the real Memorystore SDK manages
// instances, not the Redis data plane. The driver's data-plane methods
// (Set/Get/Incr/…) have no cloud-SDK surface and are out of scope. Redis
// Cluster, Valkey and Memcached are separate APIs and are not modeled.
package memorystore

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/lro"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
)

const (
	pathPrefix       = "/v1/projects/"
	locationsSeg     = "locations"
	instancesSeg     = "instances"
	operationsSeg    = "operations"
	minResourceParts = 4 // [projects, {p}, locations, {l}]
	subResourceParts = 3 // [instances, {i}, authString]

	authStringSeg  = "authString"
	upgradeVerb    = "upgrade"
	failoverVerb   = "failover"
	exportVerb     = "export"
	importVerb     = "import"
	rescheduleVerb = "rescheduleMaintenance"
)

// Handler serves redis.googleapis.com v1 requests against a cache driver.
type Handler struct {
	cache cachedriver.Cache

	// ops records created operations with the shared poller so a client that
	// polls the returned operation name gets the typed response (and unknown
	// names 404). Nil in a standalone package server, where this handler serves
	// its own /operations/ poll.
	ops *lro.Registry

	// shared leaves zonal locations to Filestore; Redis is regional only.
	shared bool

	// clock stamps operation ids.
	clock config.Clock
}

// SetSharedPath turns on the rules for a server that also mounts Filestore.
func (h *Handler) SetSharedPath() { h.shared = true }

// SetOperationRegistry wires the shared LRO poller so created operations are
// resolvable (with their response) through the full server's operations host.
func (h *Handler) SetOperationRegistry(reg *lro.Registry) { h.ops = reg }

// New returns a Memorystore handler backed by c.
func New(c cachedriver.Cache) *Handler {
	return &Handler{cache: c, clock: config.RealClock{}}
}

// route holds the parsed components of a Memorystore v1 path.
type route struct {
	project  string
	location string
	resource string // "instances" or "operations"
	name     string // instance id or operation id; empty for the collection
	verb     string // instance verb: "upgrade", "failover", …, or "authString"
}

// parseRoute extracts the components of a Memorystore v1 path. It recognizes
// only the instances and operations resources under a locations scope.
func parseRoute(urlPath string) (route, bool) {
	if !strings.HasPrefix(urlPath, pathPrefix) {
		return route{}, false
	}

	parts := strings.Split(strings.TrimPrefix(urlPath, "/v1/"), "/")
	if len(parts) < minResourceParts || parts[0] != "projects" || parts[2] != locationsSeg {
		return route{}, false
	}

	rt := route{project: parts[1], location: parts[3]}

	rest := parts[minResourceParts:]
	if len(rest) == 0 {
		return route{}, false
	}

	rt.resource = rest[0]
	if rt.resource != instancesSeg && rt.resource != operationsSeg {
		return route{}, false
	}

	switch len(rest) {
	case 1:
		return rt, true
	case 2:
		rt.name = rest[1]
		if rt.resource == instancesSeg {
			rt.name, rt.verb = splitVerb(rest[1])
		}

		return rt, true
	case subResourceParts:
		if rt.resource != instancesSeg || rest[2] != authStringSeg {
			return route{}, false
		}

		rt.name, rt.verb = rest[1], authStringSeg

		return rt, true
	default:
		return route{}, false
	}
}

// splitVerb separates a known custom verb from an instance id. An unknown suffix
// stays part of the id.
func splitVerb(segment string) (name, verb string) {
	id, suffix, ok := strings.Cut(segment, ":")
	if !ok {
		return segment, ""
	}

	switch suffix {
	case upgradeVerb, failoverVerb, exportVerb, importVerb, rescheduleVerb:
		return id, suffix
	}

	return segment, ""
}

// Matches reports whether the handler serves r.
func (h *Handler) Matches(r *http.Request) bool {
	return h.claims(r)
}

// claims accepts /v1/projects/{p}/locations/{l}/{instances|operations}[/...]
// paths. The {instances|operations} guard keeps it disjoint from the other
// /v1/projects/ handlers (functions, clusters, secrets, databases, …).
//
// An /operations/{op} path is claimed only when this handler has no shared
// LRO registry (a standalone package server, which must answer its own polls).
// In an assembled server h.ops is the same *lro.Registry the shared poller
// consults, and that poller is registered ahead of this handler, so it always
// wins first-match-wins routing for every verb (GET/cancel/DELETE) on every
// operation name, known or not. This handler never needs to (and, per this
// guard, no longer does) answer for operations it didn't create.
func (h *Handler) claims(r *http.Request) bool {
	rt, ok := parseRoute(r.URL.Path)
	if !ok {
		return false
	}

	if (rt.resource == operationsSeg && h.ops != nil) || (h.shared && sharedpath.IsZone(rt.location)) {
		return false
	}

	return !sharedpath.Yield(r, sharedpath.Redis, sharedpath.File, sharedpath.SecureSourceManager, sharedpath.DataFusion)
}

// Routes declares the instances and operations, shared with other services.
func (h *Handler) Routes() []server.Route {
	return []server.Route{
		sharedpath.Shared(instancesSeg).Choose(sharedpath.Redis, h.claims),
		sharedpath.LocationOperations().Choose(sharedpath.Redis, h.claims),
	}
}

// ServeHTTP routes on the parsed path and method.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rt, ok := parseRoute(r.URL.Path)
	if !ok {
		gcprest.WriteError(w, http.StatusNotFound, "notFound", "unrecognized Memorystore path")
		return
	}

	switch rt.resource {
	case operationsSeg:
		h.serveOperation(w, r, rt)
	case instancesSeg:
		h.serveInstances(w, r, rt)
	default:
		gcprest.WriteError(w, http.StatusNotFound, "notFound", "unsupported resource: "+rt.resource)
	}
}

func (h *Handler) serveInstances(w http.ResponseWriter, r *http.Request, rt route) {
	if rt.name == "" {
		switch r.Method {
		case http.MethodPost:
			h.createInstance(w, r, rt)
		case http.MethodGet:
			h.listInstances(w, r, rt)
		default:
			writeUnsupported(w)
		}

		return
	}

	if rt.verb != "" {
		h.serveInstanceVerb(w, r, &rt)
		return
	}

	switch r.Method {
	case http.MethodGet:
		h.getInstance(w, r, rt)
	case http.MethodPatch:
		h.patchInstance(w, r, rt)
	case http.MethodDelete:
		h.deleteInstance(w, r, rt)
	default:
		writeUnsupported(w)
	}
}

// serveOperation handles Operations.Get. Because mutations complete inline (the
// mutating handlers return a done=true operation), a subsequent poll GET simply
// re-reports a completed operation. The operation state is not persisted, so we
// synthesize a terminal operation for the requested id.
func (h *Handler) serveOperation(w http.ResponseWriter, r *http.Request, rt route) {
	if r.Method != http.MethodGet {
		writeUnsupported(w)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, operationJSON{
		Name: operationResourceName(rt.project, rt.location, rt.name),
		Done: true,
	})
}

func writeUnsupported(w http.ResponseWriter) {
	gcprest.WriteError(w, http.StatusBadRequest, "badRequest", "unsupported Memorystore operation")
}
