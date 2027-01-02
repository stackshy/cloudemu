// Package resourcemanager implements cloudresourcemanager.googleapis.com as a
// server.Handler: the v1 and v3 project lifecycle plus the project and
// organization IAM policy surface.
//
//	v1: POST/GET /v1/projects, GET/PUT/DELETE /v1/projects/{p},
//	    POST /v1/projects/{p}:{undelete|getAncestry}, GET /v1/operations/pc.{n}
//	v3: POST/GET /v3/projects, GET /v3/projects:search,
//	    GET/PATCH/DELETE /v3/projects/{p}, POST /v3/projects/{p}:{undelete|move},
//	    GET /v3/operations/{op}
//	liens: POST/GET /v{1,3}/liens, GET/DELETE /v{1,3}/liens/{lien}
//	IAM: POST /v{1,3}/projects/{p}:{getIamPolicy|setIamPolicy|testIamPermissions}
//	     POST /v1/organizations/{org}:{getIamPolicy|setIamPolicy|testIamPermissions}
//
// Deleting a project moves it to DELETE_REQUESTED and keeps its id reserved. A
// project nobody created answers 403, as real GCP does not tell it from one the
// caller may not see.
//
// These are the endpoints Terraform's google_project_iam_* and
// google_organization_iam_* resources drive via read-modify-write with an
// etag, and the ones google.golang.org/api/cloudresourcemanager/v1 clients call.
//
// The emulator accepts every organization id, the same stance the iam handler
// takes for organization custom roles. Policies live in the shared
// resource IAM driver under "projects/{p}" and "organizations/{o}", so etag,
// updateMask and conditional-binding rules match every other GCP resource
// policy.
package resourcemanager

import (
	"net/http"
	"regexp"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpiam"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	"github.com/stackshy/cloudemu/v2/services/resourcemanager/driver"
)

const (
	projectsColl = "projects"
	orgsColl     = "organizations"
	orgsPrefix   = "/v1/" + orgsColl + "/"
)

// Handler serves the project lifecycle and the project and organization IAM verbs.
type Handler struct {
	crm driver.ResourceManager
	iam gcpiam.Store
}

// New returns a Cloud Resource Manager handler over crm, keeping IAM policies
// in iam.
func New(crm driver.ResourceManager, iam gcpiam.Store) *Handler {
	return &Handler{crm: crm, iam: iam}
}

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
	coll    string // projects, organizations, liens or operations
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
	case strings.HasPrefix(p, v1Liens), strings.HasPrefix(p, v3Liens):
		return parseLien(p)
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

// claims accepts the project lifecycle, project number lookups, the operation
// names this handler mints, and the IAM verbs on a single project or
// organization segment. The no-'/' guard keeps it disjoint from the iam handler
// (serviceAccounts, roles, organization roles), Monitoring, Firestore and every
// other /v1/projects/ handler.
func (*Handler) claims(r *http.Request) bool {
	rt, ok := parse(r.URL.Path)

	return ok && rt.served(r.Method)
}

// Routes declares the projects, the policy verbs of an organization and the
// operations.
func (h *Handler) Routes() []server.Route {
	return server.WithCodec(gcprest.ProjectsAPI{Answers: answersForProject}, append(sharedpath.Routes(serviceLabel, h.claims,
		v1Projects,
		v3Projects,
		v3Projects+":"+searchVerb,
		v3Projects+"/{project}",
		orgsPrefix+"{organization}",
		v1Liens,
		v1Liens+"/{lien}",
		v3Liens,
		v3Liens+"/{lien}",
	),
		sharedpath.ProjectVerbs().Choose(serviceLabel, h.claims),
		sharedpath.RootOperations().Choose(serviceLabel, h.claims),
	))
}

// answersForProject reports whether the handler answers for a missing project
// itself: a call on the project, such as get and undelete. The IAM policy is
// only for an active project.
func answersForProject(path string) bool {
	rt, ok := parse(path)

	return ok && !gcpiam.IsVerb(rt.verb)
}

// served reports whether this handler serves method on the route.
func (rt route) served(method string) bool {
	switch {
	case rt.coll == orgsColl:
		return method == http.MethodPost && gcpiam.IsVerb(rt.verb)
	case rt.coll == opsColl:
		return method == http.MethodGet && (rt.version == versionV1 || v3OpRe.MatchString(rt.id))
	case rt.coll == liensColl:
		return true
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
	case rt.coll == liensColl:
		h.serveLiens(w, r, rt)
	case rt.version == versionV1:
		h.serveV1(w, r, rt)
	default:
		h.serveV3(w, r, rt)
	}
}

func methodNotAllowed(w http.ResponseWriter) {
	gcprest.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, gcprest.ReasonMethodNotAllowed, "method not allowed"))
}
