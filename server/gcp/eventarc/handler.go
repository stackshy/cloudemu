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

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpiam"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

const (
	pathPrefix   = "/v1/projects/"
	projectsSeg  = "projects"
	locationsSeg = "locations"
	triggersSeg  = ebdriver.EventarcTrigger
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

	// functions and cloudRun resolve a trigger's destination to an existing
	// Cloud Function / Cloud Run service so Create/Patch can reject a trigger
	// that routes to a resource that doesn't exist. Nil (the default) skips
	// that half of destination validation gracefully. A standalone package
	// server that doesn't wire the peer service keeps accepting any
	// destination, as before.
	functions FunctionResolver
	cloudRun  CloudRunResolver
	workflows WorkflowResolver

	// clock stamps updateTime and event times.
	clock config.Clock

	// resources serves everything but triggers; nil when the backend does not
	// implement it, which leaves those collections unclaimed.
	resources ebdriver.EventarcResources
	transport Transport
	iam       gcpiam.Store

	// triggers stores triggers; nil when the backend does not implement it.
	triggers ebdriver.EventarcTriggers
	rules    ebdriver.EventarcTriggerRules
}

// New returns an Eventarc handler backed by b. Update and event times follow
// clock.
func New(b ebdriver.EventBus, clock config.Clock) *Handler {
	h := &Handler{bus: b, clock: clock}
	h.resources, _ = b.(ebdriver.EventarcResources)
	h.triggers, _ = b.(ebdriver.EventarcTriggers)
	h.rules, _ = b.(ebdriver.EventarcTriggerRules)

	return h
}

// SetIAMStore shares the server's resource IAM policy store.
func (h *Handler) SetIAMStore(s gcpiam.Store) { h.iam = s }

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
	case triggersSeg, providersSeg:
		return rt, true
	case ebdriver.EventarcGoogleChannelConfig:
		return rt, len(parts) == collectionParts
	}

	_, ok := resourceTypeOf(rt.collection)

	return rt, ok
}

// serviceLabel is the googleapis host label of the API.
const serviceLabel = "eventarc"

// claims accepts Eventarc v1 paths. Their collection names are disjoint from
// the other /v1/projects/ GCP handlers.
func (h *Handler) claims(r *http.Request) bool {
	rt, ok := parseRoute(r.URL.Path)

	switch {
	case !ok:
		return false
	case rt.collection == triggersSeg:
		return true
	default:
		return h.resources != nil
	}
}

// Routes declares the Eventarc collections.
func (h *Handler) Routes() []server.Route {
	return server.WithCodec(gcprest.OnePlatform, append(sharedpath.LocationRoutes(serviceLabel, h.claims,
		triggersSeg, providersSeg, ebdriver.EventarcGoogleChannelConfig, ebdriver.EventarcChannel,
		ebdriver.EventarcChannelConnection, ebdriver.EventarcMessageBus, ebdriver.EventarcEnrollment,
		ebdriver.EventarcPipeline, ebdriver.EventarcGoogleAPISource,
	),
		sharedpath.LocationOperations().Choose(serviceLabel, h.claims),
	))
}

// ServeHTTP dispatches on method and path shape.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rt, ok := parseRoute(r.URL.Path)
	if !ok {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "malformed Eventarc v1 path"))
		return
	}

	switch rt.collection {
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
		gcprest.WriteCErr(w, cerrors.New(cerrors.NotFound, "unsupported method "+rt.verb))
		return
	}

	if _, err := h.rule(r.Context(), rt); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcpiam.Serve(w, r, rt.verb, triggerResourceName(rt.project, rt.location, rt.id), h.iam)
}
