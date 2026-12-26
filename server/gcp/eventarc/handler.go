// Package eventarc implements the eventarc.googleapis.com v1 REST API as a
// server.Handler.
//
// Triggers are stored on the shared eventbus driver, which has no notion of a
// trigger:
//
//   - Each project and location gets a backing event bus, created by the first
//     trigger and never shown to clients.
//   - A trigger is a driver rule keyed by the trigger id. Its eventFilters are
//     the rule's EventPattern, its destination is one target, and the remaining
//     fields are kept as JSON in the rule's Description.
//
// Channels, channel connections, providers, the Google channel config and the
// Eventarc Advanced resources are served from the provider's
// driver.EventarcResources. Message buses and pipelines are control plane only:
// publishing to a bus is a separate API (eventarcpublishing) that is not served.
//
// Create and Patch validate a trigger: eventFilters must include a "type" filter
// (an audit-log trigger also needs "serviceName" and "methodName"), and when a
// Cloud Functions or Cloud Run resolver is wired the destination must exist.
// Every mutation returns a completed long-running operation.
package eventarc

import (
	"net/http"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/gcp/resourceiam"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/lro"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpiam"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

const (
	pathPrefix    = "/v1/projects/"
	projectsSeg   = "projects"
	locationsSeg  = "locations"
	triggersSeg   = "triggers"
	operationsSeg = "operations"
)

// A collection path is [projects, {p}, locations, {l}, {collection}] and a
// resource path has the id appended.
const (
	collectionParts  = 5
	resourceParts    = 6
	triggerNameParts = resourceParts
)

// Handler serves eventarc.googleapis.com v1 trigger requests against an
// eventbus driver.
type Handler struct {
	bus ebdriver.EventBus

	// ops records created operations with the shared poller so a client that
	// polls the returned operation name gets the typed response (and unknown
	// names 404). Nil in a standalone package server.
	ops *lro.Registry

	// functions and cloudRun resolve a trigger's destination to an existing
	// Cloud Function / Cloud Run service so Create/Patch can reject a trigger
	// that routes to a resource that doesn't exist. Nil (the default) skips
	// that half of destination validation gracefully. A standalone package
	// server that doesn't wire the peer service keeps accepting any
	// destination, as before.
	functions FunctionResolver
	cloudRun  CloudRunResolver
	workflows WorkflowResolver

	// clock stamps operation ids and metadata.
	clock config.Clock

	// resources serves everything but triggers; nil when the backend does not
	// implement it, which leaves those collections unclaimed.
	resources ebdriver.EventarcResources
	transport Transport
	iam       gcpiam.Store

	// createMu serializes trigger creation.
	createMu sync.Mutex
}

// New returns an Eventarc handler backed by b.
func New(b ebdriver.EventBus) *Handler {
	h := &Handler{bus: b, clock: config.RealClock{}, iam: resourceiam.New()}
	h.resources, _ = b.(ebdriver.EventarcResources)

	return h
}

// SetClock makes operation times and updateTime follow c.
func (h *Handler) SetClock(c config.Clock) {
	if c != nil {
		h.clock = c
	}
}

// SetIAMStore shares the server's resource IAM policy store.
func (h *Handler) SetIAMStore(s gcpiam.Store) { h.iam = s }

// SetOperationRegistry wires the shared LRO poller so created operations are
// resolvable (with their response) through the full server's operations host.
func (h *Handler) SetOperationRegistry(reg *lro.Registry) { h.ops = reg }

// SetFunctionResolver wires the Cloud Functions backend so a trigger whose
// destination names a Cloud Function is validated against it at Create/Patch
// time. The cloudfunctions driver satisfies this via GetFunction.
func (h *Handler) SetFunctionResolver(r FunctionResolver) { h.functions = r }

// SetCloudRunResolver is the Cloud Run analog of SetFunctionResolver. The
// cloudrun driver satisfies this via GetService.
func (h *Handler) SetCloudRunResolver(r CloudRunResolver) { h.cloudRun = r }

// SetWorkflowResolver is the Workflows analog of SetFunctionResolver.
func (h *Handler) SetWorkflowResolver(r WorkflowResolver) { h.workflows = r }

type route struct {
	project    string
	location   string
	collection string
	id         string // empty for the collection
	verb       string // custom method on the resource, such as getIamPolicy
}

// parseRoute extracts the components of an Eventarc v1 path.
func parseRoute(urlPath string) (route, bool) {
	if !strings.HasPrefix(urlPath, pathPrefix) {
		return route{}, false
	}

	parts := strings.Split(strings.TrimPrefix(urlPath, "/v1/"), "/")
	if len(parts) < collectionParts || len(parts) > resourceParts ||
		parts[0] != projectsSeg || parts[2] != locationsSeg {
		return route{}, false
	}

	rt := route{project: parts[1], location: parts[3], collection: parts[4]}
	if len(parts) == resourceParts {
		rt.id, rt.verb, _ = strings.Cut(parts[5], ":")
	}

	switch rt.collection {
	case triggersSeg, operationsSeg, providersSeg:
		return rt, true
	case ebdriver.EventarcGoogleChannelConfig:
		return rt, len(parts) == collectionParts
	}

	_, ok := resourceTypeOf(rt.collection)

	return rt, ok
}

// serviceLabel is the googleapis host label of the API.
const serviceLabel = "eventarc"

// Matches reports whether the handler serves r.
func (h *Handler) Matches(r *http.Request) bool {
	return h.claims(r)
}

// claims accepts Eventarc v1 paths. Their collection names are disjoint from
// the other /v1/projects/ GCP handlers, so registration order is unconstrained.
//
// An operations path is claimed only without a shared LRO registry (a
// standalone package server, which must answer its own polls): an assembled
// server registers the shared poller ahead of this handler.
func (h *Handler) claims(r *http.Request) bool {
	rt, ok := parseRoute(r.URL.Path)

	switch {
	case !ok:
		return false
	case rt.collection == operationsSeg:
		return h.ops == nil
	case rt.collection == triggersSeg:
		return true
	default:
		return h.resources != nil
	}
}

// Routes declares the Eventarc collections and, shared, the operations.
func (h *Handler) Routes() []server.Route {
	return append(sharedpath.LocationRoutes(serviceLabel, h.claims,
		triggersSeg, providersSeg, ebdriver.EventarcGoogleChannelConfig, ebdriver.EventarcChannel,
		ebdriver.EventarcChannelConnection, ebdriver.EventarcMessageBus, ebdriver.EventarcEnrollment,
		ebdriver.EventarcPipeline, ebdriver.EventarcGoogleAPISource,
	),
		sharedpath.LocationOperations().Choose(serviceLabel, h.claims),
	)
}

// ServeHTTP dispatches on method and path shape.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rt, ok := parseRoute(r.URL.Path)
	if !ok {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "malformed Eventarc v1 path")
		return
	}

	switch rt.collection {
	case operationsSeg:
		// Operations complete synchronously; any poll resolves to done.
		gcprest.WriteJSON(w, http.StatusOK, operationJSON{
			Name: "projects/" + rt.project + "/locations/" + rt.location + "/operations/" + rt.id,
			Done: true,
		})
	case triggersSeg:
		h.serveTrigger(w, r, &rt)
	default:
		h.serveResource(w, r, &rt)
	}
}

func (h *Handler) serveTrigger(w http.ResponseWriter, r *http.Request, rt *route) {
	if rt.verb != "" {
		h.serveTriggerIAM(w, r, rt)
		return
	}

	serveCRUD(w, r, rt, crud{
		list: h.listTriggers, create: h.createTrigger, get: h.getTrigger,
		patch: h.patchTrigger, del: h.deleteTrigger,
	})
}

func (h *Handler) serveTriggerIAM(w http.ResponseWriter, r *http.Request, rt *route) {
	if !gcpiam.IsVerb(rt.verb) {
		gcprest.WriteError(w, http.StatusNotFound, "notFound", "unsupported method "+rt.verb)
		return
	}

	if _, err := h.rule(r.Context(), rt); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcpiam.Serve(w, r, rt.verb, triggerResourceName(rt.project, rt.location, rt.id), h.iam)
}
