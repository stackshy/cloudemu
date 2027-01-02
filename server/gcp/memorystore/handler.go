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
//	GET    /v1/projects/{p}/locations[/{l}]                         : Locations
//	GET    /v1/projects/{p}/locations/{l}/operations                : ListOperations
//
// Mutating ops return a google.longrunning.Operation with done=true so SDK
// pollers terminate on the first response. The operation's `response` carries
// the Instance (Create) or an empty object (Delete). They are polled at
// server/gcp/lro.
//
// The route claims /v1/projects/{p}/locations/{l}/instances/..., a
// distinct sub-path within the /v1/projects/ family used by Firestore, IAM,
// Secret Manager, etc. Its instances guard is disjoint from those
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

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	pathPrefix       = "/v1/projects/"
	locationsSeg     = "locations"
	instancesSeg     = "instances"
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

	// shared leaves zonal locations to Filestore; Redis is regional only.
	shared bool
}

// SetSharedPath turns on the rules for a server that also mounts Filestore.
func (h *Handler) SetSharedPath() { h.shared = true }

// New returns a Memorystore handler backed by c.
func New(c cachedriver.Cache) *Handler {
	return &Handler{cache: c}
}

// route holds the parsed components of a Memorystore v1 path.
type route struct {
	project  string
	location string
	name     string // instance id; empty for the collection
	verb     string // instance verb: "upgrade", "failover", …, or "authString"
}

// fullName is the resource name of the addressed instance. The provider refuses
// one that is not in the project and location.
func (rt *route) fullName() string { return instanceResourceName(rt.project, rt.location, rt.name) }

// parseRoute extracts the components of a Memorystore v1 path. It recognizes
// only the instances resource under a locations scope.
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
	if len(rest) == 0 || rest[0] != instancesSeg {
		return route{}, false
	}

	switch len(rest) {
	case 1:
		return rt, true
	case 2:
		rt.name, rt.verb = splitVerb(rest[1])

		return rt, true
	case subResourceParts:
		if rest[2] != authStringSeg {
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

// claims accepts /v1/projects/{p}/locations/{l}/instances[/...] paths. The
// instances guard keeps it disjoint from the other /v1/projects/ handlers
// (functions, clusters, secrets, databases, …).
func (h *Handler) claims(r *http.Request) bool {
	rt, ok := parseRoute(r.URL.Path)
	if !ok {
		return false
	}

	if h.shared && sharedpath.IsZone(rt.location) {
		return false
	}

	return !sharedpath.Yield(r, sharedpath.Redis, sharedpath.File, sharedpath.SecureSourceManager, sharedpath.DataFusion)
}

// Routes declares the instances, shared with other services.
func (h *Handler) Routes() []server.Route {
	return server.WithCodec(gcprest.OnePlatform, []server.Route{
		sharedpath.Shared(instancesSeg).Choose(sharedpath.Redis, h.claims),
		sharedpath.LocationOperations().Choose(sharedpath.Redis, h.claims),
		sharedpath.Locations().Choose(sharedpath.Redis, h.claimsLocations),
	})
}

// ServeHTTP routes on the parsed path and method.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if project, location, ok := parseLocationsPath(r.URL.Path); ok {
		h.serveLocations(w, r, project, location)
		return
	}

	rt, ok := parseRoute(r.URL.Path)
	if !ok {
		gcprest.WriteCErr(w, cerrors.New(cerrors.NotFound, "unrecognized Memorystore path"))
		return
	}

	r = r.WithContext(scope.WithRegion(scope.WithProject(r.Context(), rt.project), rt.location))

	h.serveInstances(w, r, rt)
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

func writeUnsupported(w http.ResponseWriter) {
	gcprest.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, gcprest.ReasonBadRequest, "unsupported Memorystore operation"))
}
