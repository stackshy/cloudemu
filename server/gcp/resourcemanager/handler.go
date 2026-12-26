// Package resourcemanager implements cloudresourcemanager.googleapis.com as a
// server.Handler: the v1 and v3 project lifecycle plus the project and
// organization IAM policy surface.
//
//	v1: POST/GET /v1/projects, GET/PUT/DELETE /v1/projects/{p},
//	    POST /v1/projects/{p}:{undelete|getAncestry}, GET /v1/operations/pc.{n}
//	v3: POST/GET /v3/projects, GET /v3/projects:search,
//	    GET/PATCH/DELETE /v3/projects/{p}, POST /v3/projects/{p}:{undelete|move},
//	    GET /v3/operations/{op}
//	IAM: POST /v{1,3}/projects/{p}:{getIamPolicy|setIamPolicy|testIamPermissions}
//	     POST /v1/organizations/{org}:{getIamPolicy|setIamPolicy|testIamPermissions}
//
// Created projects live in the provider's resourcemanager store (no portable
// driver), which persist snapshots. Deleting a project moves it to DELETE_REQUESTED and keeps its
// id reserved. A project id nobody created is still reported ACTIVE by get,
// because every other GCP service in the emulator accepts any project id.
//
// These are the endpoints Terraform's google_project_iam_* and
// google_organization_iam_* resources drive via read-modify-write with an
// etag, and the ones google.golang.org/api/cloudresourcemanager/v1 clients call.
//
// Projects and organizations have no portable driver: the emulator accepts
// every project and organization id, the same stance the iam handler takes for
// organization custom roles. Policies live in the shared resource IAM store
// under "projects/{p}" and "organizations/{o}", so etag, updateMask and
// conditional-binding rules match every other GCP resource policy.
package resourcemanager

import (
	"net/http"
	"regexp"
	"strings"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/gcp/resourceiam"
	rm "github.com/stackshy/cloudemu/v2/providers/gcp/resourcemanager"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpiam"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

const (
	projectsColl = "projects"
	orgsColl     = "organizations"
	orgsPrefix   = "/v1/" + orgsColl + "/"
)

// Handler serves the project lifecycle and the project and organization IAM verbs.
type Handler struct {
	iam gcpiam.Store
	st  *store
	ops opdriver.Operations
}

// New returns a handler with its own policy store and a project store on clock
// that keeps no operations. The assembled server swaps in the shared policy
// store with SetIAMStore and the provider's projects with SetProjects.
func New(clock config.Clock) *Handler {
	return &Handler{iam: resourceiam.New(), st: &store{m: rm.New(clock, nil)}}
}

// SetProjects wires the provider-level project store, which persist snapshots.
func (h *Handler) SetProjects(m *rm.Mock) {
	if m != nil {
		h.st = &store{m: m}
	}
}

// SetOperations wires the operation records the project store writes.
func (h *Handler) SetOperations(ops opdriver.Operations) { h.ops = ops }

// SetIAMStore wires the shared resource IAM store.
func (h *Handler) SetIAMStore(s gcpiam.Store) { h.iam = s }

const (
	versionV1    = "v1"
	versionV3    = "v3"
	opsColl      = "operations"
	v1Projects   = "/v1/projects"
	v3Projects   = "/v3/projects"
	v1OpPrefix   = "/v1/operations/pc."
	v3OpPrefix   = "/v3/operations/"
	searchVerb   = "search"
	undeleteVerb = "undelete"
	moveVerb     = "move"
	ancestryVerb = "getAncestry"
)

// route is a parsed request path.
type route struct {
	version string // versionV1 or versionV3
	coll    string // projects, organizations or operations
	id      string // resource id, or the operation name
	verb    string // custom verb after ':' (empty for plain CRUD)
}

// parse recognizes the paths this handler serves, or ok=false.
func parse(p string) (route, bool) {
	switch {
	case strings.HasPrefix(p, v1OpPrefix):
		return route{versionV1, opsColl, strings.TrimPrefix(p, "/v1/operations/"), ""}, true
	case strings.HasPrefix(p, v3OpPrefix):
		id := strings.TrimPrefix(p, v3OpPrefix)
		return route{versionV3, opsColl, id, ""}, id != "" && !strings.Contains(id, "/")
	case p == v1Projects:
		return route{versionV1, projectsColl, "", ""}, true
	case p == v3Projects:
		return route{versionV3, projectsColl, "", ""}, true
	case p == v3Projects+":"+searchVerb:
		return route{versionV3, projectsColl, "", searchVerb}, true
	case strings.HasPrefix(p, v1Projects+"/"):
		return parseTail(versionV1, projectsColl, strings.TrimPrefix(p, v1Projects+"/"))
	case strings.HasPrefix(p, v3Projects+"/"):
		return parseTail(versionV3, projectsColl, strings.TrimPrefix(p, v3Projects+"/"))
	case strings.HasPrefix(p, orgsPrefix):
		return parseTail(versionV1, orgsColl, strings.TrimPrefix(p, orgsPrefix))
	}

	return route{}, false
}

func parseTail(version, coll, tail string) (route, bool) {
	if tail == "" || strings.Contains(tail, "/") {
		return route{}, false
	}

	rt := route{version: version, coll: coll, id: tail}
	if i := strings.LastIndex(tail, ":"); i >= 0 {
		rt.id, rt.verb = tail[:i], tail[i+1:]
	}

	return rt, rt.id != ""
}

// serviceLabel is the googleapis host label of the API.
const serviceLabel = "cloudresourcemanager"

// Matches reports whether the handler serves r.
func (h *Handler) Matches(r *http.Request) bool {
	return h.claims(r)
}

// claims accepts the project lifecycle, project number lookups, the operation
// names this handler mints, and the IAM verbs on a single project or
// organization segment. The no-'/' guard keeps it disjoint from the iam
// handler (serviceAccounts, roles, organization roles), Monitoring, Firestore
// and every other /v1/projects/ handler, but it must register ahead of the
// handlers that claim /v1/operations/ by prefix and ahead of Firestore.
func (*Handler) claims(r *http.Request) bool {
	rt, ok := parse(r.URL.Path)

	return ok && rt.served(r.Method)
}

// Routes declares the projects, the policy verbs of an organization and the
// operations.
func (h *Handler) Routes() []server.Route {
	return append(sharedpath.Routes(serviceLabel, h.claims,
		v1Projects,
		v1Projects+"/{project}",
		v3Projects,
		v3Projects+":"+searchVerb,
		v3Projects+"/{project}",
		orgsPrefix+"{organization}",
	),
		sharedpath.RootOperations().Choose(serviceLabel, h.claims),
	)
}

// served reports whether this handler serves method on the route.
func (rt route) served(method string) bool {
	switch {
	case rt.coll == orgsColl:
		return method == http.MethodPost && gcpiam.IsVerb(rt.verb)
	case rt.coll == opsColl:
		return method == http.MethodGet && (rt.version == versionV1 || v3OpRe.MatchString(rt.id))
	case rt.verb == searchVerb:
		return method == http.MethodGet
	case rt.verb == "":
		return true
	}

	return method == http.MethodPost && knownVerb(rt.verb)
}

func knownVerb(v string) bool {
	switch v {
	case undeleteVerb, moveVerb, ancestryVerb:
		return true
	}

	return gcpiam.IsVerb(v)
}

// v3OpRe matches the operation ids this handler mints for v3 mutations.
var v3OpRe = regexp.MustCompile(`^(cp|up|dp|ud|mp)\.\d+$`)

// id2 is the operation resource name for an operations route.
func (rt route) id2() string { return "operations/" + strings.TrimPrefix(rt.id, "operations/") }

// ServeHTTP dispatches by version and collection.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rt, _ := parse(r.URL.Path)

	switch {
	case gcpiam.IsVerb(rt.verb):
		gcpiam.Serve(w, r, rt.verb, rt.coll+"/"+rt.id, h.iam)
	case rt.coll == opsColl:
		h.getOperation(w, r, rt)
	case rt.version == versionV1:
		h.serveV1(w, r, rt)
	default:
		h.serveV3(w, r, rt)
	}
}

func writeAPIError(w http.ResponseWriter, e *apiError) {
	gcprest.WriteError(w, e.status, e.reason, e.msg)
}

func methodNotAllowed(w http.ResponseWriter) {
	gcprest.WriteError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
}
