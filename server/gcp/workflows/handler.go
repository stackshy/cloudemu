// Package workflows implements the Google Cloud Workflows control plane
// (workflows.googleapis.com/v1) as a server.Handler. Real
// google.golang.org/api/workflows/v1 clients, gcloud, and the Terraform google
// provider's google_workflows_workflow resource hit this handler unchanged.
//
// Coverage (workflow control plane only):
//
//	POST   /v1/…/workflows?workflowId=      : CreateWorkflow (LRO)
//	GET    /v1/…/workflows                  : ListWorkflows
//	GET    /v1/…/workflows/{id}             : GetWorkflow
//	PATCH  /v1/…/workflows/{id}?updateMask= : PatchWorkflow (LRO)
//	DELETE /v1/…/workflows/{id}             : DeleteWorkflow (LRO)
//	GET    /v1/…/operations/{op}            : Operations.Get (shared poller)
//
// Every mutating RPC returns a google.longrunning.Operation with done=true and
// the resulting resource embedded in `response` as a typed Any, so an SDK or
// Terraform LRO wait terminates on the first poll instead of hanging.
//
// Location-scoped operations: Workflows' operations live under
// /v1/projects/{p}/locations/{l}/operations, the same space the shared GCP LRO
// poller owns. This handler never claims them. The workflows resource-type
// guard keeps this handler disjoint from every other /v1/projects/ handler
// (Composer's environments, Cloud Deploy's pipelines, Scheduler's jobs, …).
package workflows

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	wdriver "github.com/stackshy/cloudemu/v2/services/workflows/driver"
)

const (
	pathPrefix       = "/v1/projects/"
	projectsSeg      = "projects"
	locationsSeg     = "locations"
	workflowsColl    = "workflows"
	minResourceParts = 4 // [projects, {p}, locations, {l}]
	itemParts        = 2 // [resource, {name}]

	workflowTypeURL   = "type.googleapis.com/google.cloud.workflows.v1.Workflow"
	verbListRevisions = "listRevisions"
)

// Handler serves workflows.googleapis.com v1 requests against a Workflows
// driver.
type Handler struct {
	db wdriver.Workflows
}

// New returns a Cloud Workflows handler backed by db.
func New(db wdriver.Workflows) *Handler { return &Handler{db: db} }

// route holds the parsed components of a Cloud Workflows v1 path.
type route struct {
	project  string
	location string
	resource string // "workflows"
	name     string // resource id; empty for the collection
}

// parseRoute extracts the components of a Cloud Workflows v1 path. It
// recognizes only the workflows resource under a locations scope.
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

	return buildRoute(parts[1], parts[3], rest)
}

// buildRoute turns the validated trailing path segments into a route. rest is
// either the collection ([resource]) or one item ([resource, name]). An item
// segment may carry a colon custom method (for example wf:listRevisions), which
// parseItemSegment validates.
func buildRoute(project, location string, rest []string) (route, bool) {
	rt := route{project: project, location: location, operations: rest[0] == operationsSeg}

	if len(rest) == 1 {
		return rt, true
	}

	name, verb, ok := parseItemSegment(rest[0], rest[1])

	if !ok {
		return route{}, false
	}

	rt.name = name
	rt.verb = verb

	return rt, true
}

// parseItemSegment splits an item path segment into its resource id and optional
// colon verb. Only workflow items may carry a verb, and listRevisions is the
// only verb this handler recognizes; unknown verbs and empty ids are rejected.
// Operations segments are returned unchanged because the workflow verb syntax
// does not apply to them.
func parseItemSegment(resource, segment string) (id, verb string, ok bool) {
	if resource != workflowsColl {
		return segment, "", true
	}

	cutName, cutVerb, found := strings.Cut(segment, ":")

	if cutName == "" {
		return "", "", false
	}

	if found && cutVerb != verbListRevisions {
		return "", "", false
	}

	return cutName, cutVerb, true
}

// knownResource reports whether seg is a resource collection this handler
// serves.
func knownResource(seg string) bool {
	return seg == workflowsColl
}

// serviceLabel is the googleapis host label of the API.
const serviceLabel = "workflows"

// claims accepts /v1/projects/{p}/locations/{l}/workflows[/…] paths. The
// workflows guard keeps it disjoint from the other /v1/projects/ handlers. The
// shared poller (server/gcp/lro) serves the operations.
func (*Handler) claims(r *http.Request) bool {
	_, ok := parseRoute(r.URL.Path)

	return ok
}

// Routes declares the workflows.
func (h *Handler) Routes() []server.Route {
	return server.WithCodec(gcprest.OnePlatform, append(sharedpath.LocationRoutes(serviceLabel, h.claims, workflowsColl),
		sharedpath.LocationOperations().Choose(serviceLabel, h.claims),
	))
}

// ServeHTTP routes on the parsed path and method.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rt, ok := parseRoute(r.URL.Path)
	if !ok {
		gcprest.WriteCErr(w, cerrors.New(cerrors.NotFound, "unrecognized Cloud Workflows path"))
		return
	}

	if rt.verb != "" {
		h.serveVerb(w, r, rt)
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
		h.createWorkflow(w, r, rt)
	case http.MethodGet:
		h.listWorkflows(w, r, rt)
	default:
		writeMethodNotAllowed(w)
	}
}

// serveItem dispatches item-level requests (get, patch, delete).
func (h *Handler) serveItem(w http.ResponseWriter, r *http.Request, rt route) {
	switch r.Method {
	case http.MethodGet:
		h.getWorkflow(w, r, rt)
	case http.MethodPatch:
		h.patchWorkflow(w, r, rt)
	case http.MethodDelete:
		h.deleteWorkflow(w, r, rt)
	default:
		writeMethodNotAllowed(w)
	}
}

// serveVerb dispatches a colon custom method on a workflow item.
func (h *Handler) serveVerb(w http.ResponseWriter, r *http.Request, rt route) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	h.listWorkflowRevisions(w, r, rt)
}

// resourceName builds the full resource name for a workflow.
func resourceName(project, location, id string) string {
	return "projects/" + project + "/locations/" + location + "/" + workflowsColl + "/" + id
}

func writeMethodNotAllowed(w http.ResponseWriter) {
	gcprest.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, gcprest.ReasonMethodNotAllowed, "method not allowed"))
}
