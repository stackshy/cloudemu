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
// Created projects live in the handler's own store (no portable driver, like
// cloudbilling). Deleting a project moves it to DELETE_REQUESTED and keeps its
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
	"github.com/stackshy/cloudemu/v2/server/wire/gcpiam"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

const (
	projectsColl = "projects"
	orgsColl     = "organizations"
	orgsPrefix   = "/v1/" + orgsColl + "/"

	// projectNumber is the number every project reports. GCS reports the same
	// one on its buckets, so a client that resolves the number (as Terraform's
	// google_service_networking_connection does) sees a consistent value.
	projectNumber = "123456789012"
)

// Handler serves the project lifecycle and the project and organization IAM verbs.
type Handler struct {
	iam gcpiam.Store
	st  *store
}

// New returns a handler with its own policy store. The assembled server swaps
// in the shared store with SetIAMStore.
func New() *Handler {
	return &Handler{iam: resourceiam.New(), st: newStore()}
}

// SetClock makes project timestamps follow clk (a FakeClock in tests).
func (h *Handler) SetClock(clk config.Clock) {
	if clk != nil {
		h.st.now = clk.Now
	}
}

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

// Matches claims the project lifecycle, project number lookups, the operation
// names this handler mints, and the IAM verbs on a single project or
// organization segment. The no-'/' guard keeps it disjoint from the iam
// handler (serviceAccounts, roles, organization roles), Monitoring, Firestore
// and every other /v1/projects/ handler, but it must register ahead of the
// handlers that claim /v1/operations/ by prefix and ahead of Firestore.
func (*Handler) Matches(r *http.Request) bool {
	rt, ok := parse(r.URL.Path)

	return ok && rt.served(r.Method)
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
		h.getOperation(w, rt)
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
