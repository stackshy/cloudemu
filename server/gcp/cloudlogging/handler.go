// Package cloudlogging implements the Cloud Logging (logging.googleapis.com) v2
// REST API as a server.Handler. It only translates the wire format; the rules
// live in the backend behind driver.GCPLogging.
//
// Served paths, where {parent} is projects/{p}, organizations/{o},
// folders/{f} or billingAccounts/{b}:
//
//	POST /v2/entries:write, /v2/entries:list
//	GET  /v2/monitoredResourceDescriptors
//	     /v2/{parent}/logs[/{log}]
//	     /v2/{parent}/sinks[/{sink}]
//	     /v2/{parent}/exclusions[/{exclusion}]
//	     /v2/{parent}/metrics[/{metric}]
//	     /v2/{parent}/locations/{l}/buckets[/{bucket}[/views[/{view}]]]
//	POST .../buckets:createAsync, .../buckets/{bucket}:updateAsync (done operations)
//
// The /v2/ URL space is disjoint from the /v1/projects/ family (Firestore, IAM,
// ...), /compute/v1/, and /dns/v1/, so registration order relative to them is
// unconstrained. Registered before the GCS fallback for consistency.
package cloudlogging

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	logdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
)

const (
	verbCreateAsync = "createAsync"
	verbUpdateAsync = "updateAsync"

	basePrefix           = "/v2/"
	entriesWrite         = "/v2/entries:write"
	entriesList          = "/v2/entries:list"
	resourceDescriptors  = "/v2/monitoredResourceDescriptors"
	logsCollection       = "logs"
	sinksCollection      = "sinks"
	exclusionsCollection = "exclusions"
	metricsCollection    = "metrics"
	bucketsCollection    = "buckets"
	viewsCollection      = "views"
	projectsSeg          = "projects"
	locationsSeg         = "locations"
)

// Handler serves logging.googleapis.com v2 requests against a logging driver.
type Handler struct {
	logs logdriver.Logging
}

// New returns a Cloud Logging handler backed by l.
func New(l logdriver.Logging) *Handler {
	return &Handler{logs: l}
}

// route is a parsed {parent}/{collection} URL.
type route struct {
	parent     string
	location   string
	collection string
	// id is what follows the collection; it may contain slashes.
	id string
	// verb is a custom method suffix such as createAsync.
	verb string
}

// parseRoute parses a resource URL. ok is false for paths this handler does
// not own.
func parseRoute(p string) (rt route, ok bool) {
	const collectionSegments = 3

	rest, found := strings.CutPrefix(p, basePrefix)
	if !found {
		return route{}, false
	}

	parts := strings.Split(rest, "/")
	if len(parts) < collectionSegments {
		return route{}, false
	}

	if rt.parent, ok = parentFrom(parts[0], parts[1]); !ok {
		return route{}, false
	}

	switch parts[2] {
	case logsCollection, sinksCollection, exclusionsCollection, metricsCollection:
		rt.collection = parts[2]
		rt.id = strings.Join(parts[collectionSegments:], "/")

		return rt, true
	case locationsSeg:
		return parseBucketRoute(rt.parent, parts)
	default:
		return route{}, false
	}
}

func parentFrom(kind, id string) (string, bool) {
	switch {
	case id == "":
		return "", false
	case kind == projectsSeg:
		return id, true
	case kind == "organizations" || kind == "folders" || kind == "billingAccounts":
		return kind + "/" + id, true
	default:
		return "", false
	}
}

// parseBucketRoute finishes a {parent}/locations/{l}/buckets route.
func parseBucketRoute(parent string, parts []string) (route, bool) {
	const bucketSegments = 5

	if len(parts) < bucketSegments {
		return route{}, false
	}

	collection, verb, _ := strings.Cut(parts[4], ":")
	if collection != bucketsCollection || verb != "" && verb != verbCreateAsync {
		return route{}, false
	}

	rt := route{parent: parent, location: parts[3], collection: bucketsCollection, verb: verb}
	rt.id = strings.Join(parts[bucketSegments:], "/")

	if id, v, found := strings.Cut(rt.id, ":"); found {
		rt.id, rt.verb = id, v
	}

	return rt, true
}

// Matches reports whether the handler serves r.
func (h *Handler) Matches(r *http.Request) bool {
	return h.claims(r)
}

// claims accepts the logging.googleapis.com v2 URL space.
func (*Handler) claims(r *http.Request) bool {
	switch r.URL.Path {
	case entriesWrite, entriesList, resourceDescriptors:
		return true
	}

	_, ok := parseRoute(r.URL.Path)

	return ok
}

// Routes declares the Logging API.
func (h *Handler) Routes() []server.Route {
	return sharedpath.Routes("logging", h.claims,
		entriesWrite,
		entriesList,
		resourceDescriptors,

		basePrefix+"{parentType}/{parent}/"+logsCollection+"/**",
		basePrefix+"{parentType}/{parent}/"+sinksCollection+"/**",
		basePrefix+"{parentType}/{parent}/"+exclusionsCollection+"/**",
		basePrefix+"{parentType}/{parent}/"+metricsCollection+"/**",
		basePrefix+"{parentType}/{parent}/"+locationsSeg+"/{location}/"+bucketsCollection+"/**",
		basePrefix+"{parentType}/{parent}/"+locationsSeg+"/{location}/"+bucketsCollection+":"+verbCreateAsync,
	)
}

// ServeHTTP routes on the path and method.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	gcp, ok := h.logs.(logdriver.GCPLogging)
	if !ok {
		gcprest.WriteError(w, http.StatusNotImplemented, "notImplemented",
			"this logging backend does not implement Cloud Logging")
		return
	}

	switch r.URL.Path {
	case entriesWrite:
		if allow(w, r, http.MethodPost) {
			writeEntries(w, r, gcp)
		}

		return
	case entriesList:
		if allow(w, r, http.MethodPost) {
			listEntries(w, r, gcp)
		}

		return
	case resourceDescriptors:
		if allow(w, r, http.MethodGet) {
			listResourceDescriptors(w, r)
		}

		return
	}

	rt, ok := parseRoute(r.URL.Path)
	if !ok {
		gcprest.WriteError(w, http.StatusNotFound, "notFound", "unrecognized Cloud Logging path")
		return
	}

	serveResource(w, r, gcp, &rt)
}

func serveResource(w http.ResponseWriter, r *http.Request, gcp logdriver.GCPLogging, rt *route) {
	switch rt.collection {
	case logsCollection:
		serveLogs(w, r, gcp, rt)
	case sinksCollection:
		serveSinks(w, r, gcp, rt)
	case exclusionsCollection:
		serveExclusions(w, r, gcp, rt)
	case metricsCollection:
		serveMetrics(w, r, gcp, rt)
	default:
		serveBuckets(w, r, gcp, rt)
	}
}

func allow(w http.ResponseWriter, r *http.Request, method string) bool {
	if r.Method != method {
		writeMethodNotAllowed(w)
		return false
	}

	return true
}

func writeMethodNotAllowed(w http.ResponseWriter) {
	gcprest.WriteError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
}
