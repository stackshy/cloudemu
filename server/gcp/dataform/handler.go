// Package dataform implements the Google Cloud Dataform control plane
// (dataform.googleapis.com) as a server.Handler on the /v1beta1/ version prefix.
// Dataform ships a v1beta1 API only (there is no /v1/), so both the
// hashicorp/google-beta provider's google_dataform_repository resource (the
// resource lives only in google-beta) and a real
// google.golang.org/api/dataform/v1beta1 client target /v1beta1/ unchanged.
//
// Coverage (region-scoped repository control plane only, synchronous REST, no
// LRO):
//
//	POST   /v1beta1/…/repositories?repositoryId=        : CreateRepository
//	GET    /v1beta1/…/repositories                      : ListRepositories
//	GET    /v1beta1/…/repositories/{repo}               : GetRepository
//	PATCH  /v1beta1/…/repositories/{repo}?updateMask=   : PatchRepository
//	DELETE /v1beta1/…/repositories/{repo}?force=        : DeleteRepository
//	       /v1beta1/…/repositories/{repo}:getIamPolicy  : and setIamPolicy, testIamPermissions
//
// The custom verbs on a repository's Git content (:commit, :fetchHistory and
// the like) answer 501.
//
// Every RPC returns the resource (or an empty object for delete) directly with
// no google.longrunning.Operation wrapper. The repositories resource-segment
// guard keeps this handler disjoint from every other /v1beta1/projects/ handler.
//
// The nested releaseConfigs/workflowConfigs collections and the
// workspace/compilationResult/workflowInvocation data plane are out of scope
// (see BUILDOUT_BACKLOG.md).
package dataform

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpiam"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	dfdriver "github.com/stackshy/cloudemu/v2/services/dataform/driver"
)

const (
	// apiV1Beta1 is the version the Terraform provider (google-beta) uses;
	// the gapic and discovery clients use apiV1. The Repository schema is the
	// same in both.
	apiV1Beta1 = "v1beta1"
	apiV1      = "v1"

	projectsSeg     = "projects"
	locationsSeg    = "locations"
	repositoriesSeg = "repositories"

	// minParts is [projects, {p}, locations, {loc}, repositories].
	minParts = 5
)

// Handler serves dataform.googleapis.com v1beta1 requests against a Dataform
// driver.
type Handler struct {
	db dfdriver.Dataform

	// iam holds the repository IAM policies.
	iam gcpiam.Store

	// shared turns on the v1 rules for a server that also mounts Artifact
	// Registry; see shared.go.
	shared bool
}

// route holds the parsed components of a Dataform repositories path. repo is the
// repository id, empty for a collection request.
type route struct {
	project  string
	location string
	repo     string
	verb     string // custom verb on the repository, as in {repo}:commit
	v1       bool   // the /v1/ path, which Artifact Registry shares
}

// New returns a Dataform handler backed by db.
func New(db dfdriver.Dataform) *Handler { return &Handler{db: db} }

// SetIAMStore shares the server's resource IAM policy store.
func (h *Handler) SetIAMStore(s gcpiam.Store) { h.iam = s }

// parseRoute extracts the components of a Dataform repositories path under the
// /v1beta1/ or /v1/ prefix. It accepts the repositories collection and item
// forms.
func parseRoute(urlPath string) (route, bool) {
	rest, isBeta := strings.CutPrefix(urlPath, "/"+apiV1Beta1+"/")
	if !isBeta {
		var isV1 bool
		if rest, isV1 = strings.CutPrefix(urlPath, "/"+apiV1+"/"); !isV1 {
			return route{}, false
		}
	}

	parts := strings.Split(rest, "/")
	if len(parts) < minParts || parts[0] != projectsSeg || parts[2] != locationsSeg || parts[4] != repositoriesSeg {
		return route{}, false
	}

	rt := route{project: parts[1], location: parts[3], v1: !isBeta}

	switch len(parts) {
	case minParts: // repositories collection
		return rt, true
	case minParts + 1: // repositories/{repo} item
		rt.repo, rt.verb, _ = strings.Cut(parts[5], ":")
		return rt, rt.repo != ""
	default:
		return route{}, false
	}
}

// claims accepts the Dataform repositories hierarchy. The repositories
// resource-segment guard keeps it disjoint from every other /v1beta1/projects/
// handler.
func (h *Handler) claims(r *http.Request) bool {
	rt, ok := parseRoute(r.URL.Path)
	if !ok {
		return false
	}

	return !rt.v1 || h.matchesV1(r, &rt)
}

// Routes declares the repositories, shared with other services on v1.
func (h *Handler) Routes() []server.Route {
	return server.WithCodec(gcprest.OnePlatform, []server.Route{
		sharedpath.Shared(repositoriesSeg).Choose(sharedpath.Dataform, h.claims),
		{
			Service: sharedpath.Dataform,
			Match:   server.Match{Template: "/{version}/projects/{project}/locations/{location}/" + configSeg},
			Owns:    claimsConfig,
		},
	})
}

// ServeHTTP routes on whether the path addresses a collection or an item, then
// by method.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if project, location, ok := configLocation(r.URL.Path); ok {
		h.serveConfig(w, r, project, location)
		return
	}

	rt, ok := parseRoute(r.URL.Path)
	if !ok {
		gcprest.WriteCErr(w, cerrors.New(cerrors.NotFound, "unrecognized Dataform path"))
		return
	}

	if rt.repo == "" {
		h.serveCollection(w, r, &rt)
		return
	}

	if rt.verb != "" {
		h.serveVerb(w, r, &rt)
		return
	}

	h.serveItem(w, r, &rt)
}

// policyName keys the IAM policy of a repository. Artifact Registry has
// repositories of the same resource name, so the collection differs.
func policyName(rt *route) string {
	return "projects/" + rt.project + "/locations/" + rt.location + "/dataformRepositories/" + rt.repo
}

// serveVerb answers a custom verb on a repository that exists.
func (h *Handler) serveVerb(w http.ResponseWriter, r *http.Request, rt *route) {
	switch rt.verb {
	case gcpiam.VerbGet, gcpiam.VerbSet, gcpiam.VerbTest, "commit", "fetchHistory", "readFile",
		"queryDirectoryContents", "computeAccessTokenStatus", "fetchRemoteBranches", "move":
	default:
		gcprest.WriteCErr(w, cerrors.New(cerrors.NotFound, "unknown method: "+rt.verb))
		return
	}

	if _, err := h.db.GetRepository(r.Context(), rt.project, rt.location, rt.repo); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if !gcpiam.IsVerb(rt.verb) {
		gcprest.WriteCErr(w, cerrors.New(cerrors.Unimplemented, rt.verb+" is not emulated"))
		return
	}

	gcpiam.Serve(w, r, rt.verb, policyName(rt), h.iam)
}

// serveCollection routes a repositories collection request (POST create, GET
// list).
func (h *Handler) serveCollection(w http.ResponseWriter, r *http.Request, rt *route) {
	switch r.Method {
	case http.MethodPost:
		h.createRepository(w, r, rt)
	case http.MethodGet:
		h.listRepositories(w, r, rt)
	default:
		writeMethodNotAllowed(w)
	}
}

// serveItem routes a repository item request (GET get, PATCH patch, DELETE
// delete).
func (h *Handler) serveItem(w http.ResponseWriter, r *http.Request, rt *route) {
	switch r.Method {
	case http.MethodGet:
		h.getRepository(w, r, rt)
	case http.MethodPatch:
		h.patchRepository(w, r, rt)
	case http.MethodDelete:
		h.deleteRepository(w, r, rt)
	default:
		writeMethodNotAllowed(w)
	}
}

func writeMethodNotAllowed(w http.ResponseWriter) {
	gcprest.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, gcprest.ReasonMethodNotAllowed, "method not allowed"))
}
