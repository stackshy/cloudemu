// Package iam implements the GCP iam.googleapis.com v1 REST API as a
// server.Handler. Real google.golang.org/api/iam/v1 clients pointed at this
// server CRUD ServiceAccounts, custom Roles, and ServiceAccountKeys
// end-to-end.
//
// MVP coverage (v1 REST):
//
//	POST   /v1/projects/{p}/serviceAccounts                                       : Create SA
//	GET    /v1/projects/{p}/serviceAccounts/{email}                               : Get SA
//	GET    /v1/projects/{p}/serviceAccounts                                       : List SAs
//	DELETE /v1/projects/{p}/serviceAccounts/{email}                               : Delete SA
//	PATCH  /v1/projects/{p}/serviceAccounts/{email}                               : Patch SA
//	PUT    /v1/projects/{p}/serviceAccounts/{email}                               : Update SA display name
//	POST   /v1/projects/{p}/serviceAccounts/{email}/keys                          : Create key
//	GET    /v1/projects/{p}/serviceAccounts/{email}/keys/{keyId}                  : Get key
//	GET    /v1/projects/{p}/serviceAccounts/{email}/keys                          : List keys
//	DELETE /v1/projects/{p}/serviceAccounts/{email}/keys/{keyId}                  : Delete key
//	POST   /v1/projects/{p}/serviceAccounts/{email}/keys/{keyId}:disable          : Disable key
//	POST   /v1/projects/{p}/serviceAccounts/{email}/keys/{keyId}:enable           : Enable key
//	POST   /v1/projects/{p}/roles                                                 : Create role
//	GET    /v1/projects/{p}/roles/{roleId}                                        : Get role
//	GET    /v1/projects/{p}/roles                                                 : List roles
//	DELETE /v1/projects/{p}/roles/{roleId}                                        : Delete role
//	PATCH  /v1/projects/{p}/roles/{roleId}                                        : Update role
//
// iamcredentials.googleapis.com shares the service-account paths
// (:generateAccessToken, :signBlob, :signJwt). The public keys that verify the
// signatures are served on the www.googleapis.com paths of publicKeyPrefixes.
//
// All state lives in the shared iamdriver.IAM:
//
//   - Driver Users back ServiceAccounts (driver User.Name == SA email, User.ID
//     == uniqueId).
//   - Driver Roles back custom Roles (the SA-style Permissions list is
//     stashed in AssumeRolePolicyDoc as JSON).
//   - Driver AccessKeys back SA Keys (AccessKey.UserName == SA email,
//     AccessKeyID == key id, AccessKey secret == the PEM RSA private key).
//
// Disable, undelete and in-place update need the optional
// iamdriver.GCPExtras, which providers/gcp/iam implements. The resource policy of a service account lives
// in the shared google.iam.v1 policy store (see SetIAMStore).
package iam

import (
	"net/http"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpiam"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	pathPrefix         = "/v1/projects/"
	orgPathPrefix      = "/v1/organizations/"
	serviceAccountsSeg = "serviceAccounts"
	rolesSeg           = "roles"
	keysSeg            = "keys"

	undeleteVerb = "undelete"

	// domainSep splits the domain from the ID of a domain-scoped project
	// ("example.com:my-project").
	domainSep = ":"

	// Path segments after /v1/projects/ of the deepest resource of each kind:
	// {p}/roles/{role} and {p}/serviceAccounts/{email}/keys/{key}.
	maxRoleSegments = 3
	maxKeySegments  = 5
)

// Handler serves iam.googleapis.com v1 REST requests against the IAM driver.
type Handler struct {
	iam      iamdriver.IAM
	tokens   iamdriver.AccessTokens
	policies gcpiam.Store
}

// New returns an IAM handler backed by drv.
func New(drv iamdriver.IAM, opts ...Option) *Handler {
	h := &Handler{iam: drv}

	for _, opt := range opts {
		opt(h)
	}

	return h
}

// SetIAMStore sets the store that keeps service account resource policies.
func (h *Handler) SetIAMStore(s gcpiam.Store) { h.policies = s }

// store returns the GCP part of the backend, writing a 501 when the driver
// does not provide it.
func (h *Handler) store(w http.ResponseWriter) (iamdriver.GCPExtras, bool) {
	s, ok := h.iam.(iamdriver.GCPExtras)
	if !ok {
		writeError(w, http.StatusNotImplemented, "UNIMPLEMENTED", "the IAM driver does not support this method")
	}

	return s, ok
}

// checkParent asks the provider whether parent can hold a resource. It writes
// the error and returns false when it cannot. A driver without the GCP part has
// no rule to ask.
func (h *Handler) checkParent(w http.ResponseWriter, r *http.Request, parent string) bool {
	s, ok := h.iam.(iamdriver.GCPExtras)
	if !ok {
		return true
	}

	if err := s.CheckParent(r.Context(), parent); err != nil {
		writeCErr(w, err)
		return false
	}

	return true
}

// credentialRules returns the rules of GCP on keys and tokens, writing a 501
// when the driver does not have them.
func (h *Handler) credentialRules(w http.ResponseWriter) (iamdriver.GCPCredentialRules, bool) {
	s, ok := h.iam.(iamdriver.GCPCredentialRules)
	if !ok {
		writeError(w, http.StatusNotImplemented, "UNIMPLEMENTED", "the IAM driver does not support this method")
	}

	return s, ok
}

// claims recognizes IAM resources and public keys addressed by account email.
func (*Handler) claims(r *http.Request) bool {
	if isGlobalPath(r.URL.Path) || IsPublicKeyPath(r.URL.Path) {
		return true
	}

	if tail, ok := strings.CutPrefix(r.URL.Path, orgPathPrefix); ok {
		parts := strings.SplitN(tail, "/", 3) //nolint:mnd // {o}/roles[/…]
		return len(parts) >= 2 && stripVerb(parts[1]) == rolesSeg
	}

	if !strings.HasPrefix(r.URL.Path, pathPrefix) {
		return false
	}

	tail := strings.TrimPrefix(r.URL.Path, pathPrefix)

	parts := strings.Split(tail, "/")
	// parts: [project, kind, …]
	if len(parts) < 2 { //nolint:mnd // need at least project + kind
		return false
	}

	return parts[1] == serviceAccountsSeg || parts[1] == rolesSeg
}

// Routes declares the roles, the service accounts and the public keys of an
// account.
func (h *Handler) Routes() []server.Route {
	return server.WithCodec(gcprest.OnePlatform, sharedpath.Routes("iam", h.claims,
		globalRolesPath+"/**",
		queryGrantablePath,
		queryTestablePath,
		orgPathPrefix+"{organization}/"+rolesSeg+"/**",
		pathPrefix+"{project}/"+rolesSeg+"/**",
		pathPrefix+"{project}/"+serviceAccountsSeg+"/**",
		"/service_accounts/v1/**",
		"/robot/v1/**",
	))
}

// route is the parsed shape of an IAM URL after the /v1/projects/{p}/ prefix.
type route struct {
	project string
	kind    string // serviceAccountsSeg or rolesSeg
	name    string // SA email or role id, or "" for a collection
	subKind string // keysSeg, or "" for non-key paths
	subName string // key id, or "" for the collection
	verb    string // trailing ":method" (getIamPolicy, signBlob, …), or ""
}

// parseRoute splits the URL after /v1/projects/ or /v1/organizations/.
// ok=false means no IAM v1 method has that shape, so a call on an unknown child
// ("…/roles/{r}/x") never reaches its parent. A non-empty badProject means a
// /v1/projects/ segment starts with orgScopePrefix, which serveAPI rejects
// with 400 INVALID_ARGUMENT so it cannot collide with the organization scope.
func parseRoute(urlPath string) (rt route, badProject string, ok bool) {
	tail, org := strings.CutPrefix(urlPath, orgPathPrefix)
	if !org {
		tail = strings.TrimPrefix(urlPath, pathPrefix)
	}

	tail = strings.TrimRight(tail, "/")

	// GCP one-off methods are POSTs to "…/{resource}:method". Split the trailing
	// ":method" off the final segment before path splitting (SA emails and role
	// ids contain no ':', but a domain-scoped project does).
	var verb string
	if i := strings.LastIndex(tail, ":"); i > strings.LastIndex(tail, "/") {
		verb = tail[i+1:]
		tail = tail[:i]
	}

	parts := strings.Split(tail, "/")
	if !validRouteParts(parts) {
		return route{}, "", false
	}

	if !org && strings.HasPrefix(parts[0], orgScopePrefix) {
		return route{}, parts[0], false
	}

	r := route{project: parts[0], kind: parts[1], verb: verb}

	// Organization custom roles live in their own scope; an organization has
	// no service accounts.
	if org {
		if r.kind != rolesSeg {
			return route{}, "", false
		}

		r.project = orgScope(parts[0])
	}

	setRouteSegments(&r, parts)

	return r, "", true
}

func setRouteSegments(r *route, parts []string) {
	if len(parts) >= 3 { //nolint:mnd // optional resource name segment
		r.name = parts[2]
	}

	if len(parts) >= 4 { //nolint:mnd // optional sub-resource (keys)
		r.subKind = parts[3]
	}

	if len(parts) >= 5 { //nolint:mnd // optional sub-resource name (key id)
		r.subName = parts[4]
	}
}

// validRouteParts reports whether path segments have a valid depth for their
// resource kind and contain no empty segment (which would alias the parent).
func validRouteParts(parts []string) bool {
	if len(parts) < 2 { //nolint:mnd // need at least project + kind
		return false
	}

	limit := maxKeySegments
	if parts[1] == rolesSeg {
		limit = maxRoleSegments
	}

	return len(parts) <= limit && !slices.Contains(parts, "")
}

// ServeHTTP serves the public keys and the IAM v1 methods, whose responses it
// reduces to the fields the request selects.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if IsPublicKeyPath(r.URL.Path) {
		h.servePublicKeys(w, r)
		return
	}

	fields, ok := requestedFields(w, r)
	if !ok {
		return
	}

	if fields == "" {
		h.serveAPI(w, r)
		return
	}

	partial := &partialWriter{ResponseWriter: w, status: http.StatusOK}
	h.serveAPI(partial, r)
	partial.finish(fields)
}

// serveAPI routes the IAM v1 methods by URL shape and HTTP verb.
func (h *Handler) serveAPI(w http.ResponseWriter, r *http.Request) {
	if isGlobalPath(r.URL.Path) {
		h.serveGlobal(w, r)
		return
	}

	rt, badProject, ok := parseRoute(r.URL.Path)
	// Such a segment collides with the organization scope, so a driver that
	// cannot check it is refused too.
	if badProject != "" {
		if _, has := h.store(w); !has || !h.checkParent(w, r, "projects/"+badProject) {
			return
		}
	}

	if !ok {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "Method not found: "+r.Method+" "+r.URL.Path)
		return
	}

	r = r.WithContext(scope.WithProject(r.Context(), rt.project))

	switch rt.kind {
	case serviceAccountsSeg:
		h.routeServiceAccounts(w, r, &rt)
	case rolesSeg:
		h.routeRoles(w, r, &rt)
	default:
		writeError(w, http.StatusNotFound, "notFound",
			"unknown IAM resource: "+rt.kind)
	}
}

// routeServiceAccounts dispatches the /serviceAccounts/* surface.
func (h *Handler) routeServiceAccounts(w http.ResponseWriter, r *http.Request, rt *route) {
	if r = h.resolveAccountRequest(w, r, rt); r == nil {
		return
	}

	// One-off ":method" calls (getIamPolicy, signBlob, …) are POSTs on a
	// specific service account. A verb on a keys sub-resource (…/keys/{id}:disable)
	// parses into the same rt.verb + rt.name shape but must be routed to the
	// key-level dispatch below instead, so this only fires when there's no
	// sub-resource in play.
	if rt.verb != "" && rt.name != "" && rt.subKind == "" {
		h.routeSAVerb(w, r, rt)
		return
	}

	switch {
	// Collection: POST create, GET list.
	case rt.name == "":
		h.routeServiceAccountsCollection(w, r, rt.project)
	// Single SA: GET / DELETE / PATCH / PUT.
	case rt.subKind == "":
		h.routeSingleServiceAccount(w, r, rt)
	// SA keys sub-resource.
	case rt.subKind == keysSeg:
		h.routeServiceAccountKeys(w, r, rt)
	default:
		writeError(w, http.StatusNotFound, "notFound",
			"unknown serviceAccount sub-resource: "+rt.subKind)
	}
}

// routeServiceAccountsCollection dispatches the /serviceAccounts collection
// endpoint: POST create, GET list.
func (h *Handler) routeServiceAccountsCollection(w http.ResponseWriter, r *http.Request, project string) {
	switch r.Method {
	case http.MethodPost:
		h.createServiceAccount(w, r, project)
	case http.MethodGet:
		h.listServiceAccounts(w, r, project)
	default:
		writeError(w, http.StatusMethodNotAllowed, "methodNotAllowed",
			"unsupported verb on serviceAccounts collection: "+r.Method)
	}
}

// routeSingleServiceAccount dispatches GET / DELETE / PATCH / PUT on one SA.
func (h *Handler) routeSingleServiceAccount(w http.ResponseWriter, r *http.Request, rt *route) {
	switch r.Method {
	case http.MethodGet:
		h.getServiceAccount(w, r, rt.project, rt.name)
	case http.MethodDelete:
		h.deleteServiceAccount(w, r, rt.name)
	case http.MethodPatch:
		h.updateServiceAccount(w, r, rt.project, rt.name)
	case http.MethodPut:
		h.putServiceAccount(w, r, rt.project, rt.name)
	default:
		writeError(w, http.StatusMethodNotAllowed, "methodNotAllowed",
			"unsupported verb on serviceAccount: "+r.Method)
	}
}

func (h *Handler) routeServiceAccountKeys(w http.ResponseWriter, r *http.Request, rt *route) {
	// One-off ":method" calls (disable, enable) are POSTs on a specific key.
	if rt.verb != "" && rt.subName != "" {
		h.routeKeyVerb(w, r, rt)
		return
	}

	// A ":method" on the collection, such as keys:upload, is not a create.
	if rt.verb != "" && rt.subName == "" {
		writeError(w, http.StatusNotImplemented, "UNIMPLEMENTED", "cloudemu does not implement keys:"+rt.verb)
		return
	}

	switch rt.subName {
	case "":
		switch r.Method {
		case http.MethodPost:
			h.createKey(w, r, rt.project, rt.name)
		case http.MethodGet:
			h.listKeys(w, r, rt.project, rt.name)
		default:
			writeError(w, http.StatusMethodNotAllowed, "methodNotAllowed",
				"unsupported verb on keys collection: "+r.Method)
		}
	default:
		switch r.Method {
		case http.MethodGet:
			h.getKey(w, r, rt.project, rt.name, rt.subName)
		case http.MethodDelete:
			h.deleteKey(w, r, rt.name, rt.subName)
		default:
			writeError(w, http.StatusMethodNotAllowed, "methodNotAllowed",
				"unsupported verb on key: "+r.Method)
		}
	}
}

func (h *Handler) routeRoles(w http.ResponseWriter, r *http.Request, rt *route) {
	// One-off ":method" calls on a specific role (undelete) are POSTs. Route
	// them before the plain method switch, which is otherwise verb-blind.
	if rt.verb != "" && rt.name != "" {
		h.routeRoleVerb(w, r, rt)
		return
	}

	switch rt.name {
	case "":
		switch r.Method {
		case http.MethodPost:
			h.createRole(w, r, rt.project)
		case http.MethodGet:
			h.listRoles(w, r, rt.project)
		default:
			writeError(w, http.StatusMethodNotAllowed, "methodNotAllowed",
				"unsupported verb on roles collection: "+r.Method)
		}
	default:
		switch r.Method {
		case http.MethodGet:
			h.getRole(w, r, rt.project, rt.name)
		case http.MethodDelete:
			h.deleteRole(w, r, rt.project, rt.name)
		case http.MethodPatch:
			h.updateRole(w, r, rt.project, rt.name)
		default:
			writeError(w, http.StatusMethodNotAllowed, "methodNotAllowed",
				"unsupported verb on role: "+r.Method)
		}
	}
}

// routeRoleVerb dispatches one-off ":method" calls on a specific role. The
// only such method is undelete, always a POST.
func (h *Handler) routeRoleVerb(w http.ResponseWriter, r *http.Request, rt *route) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "methodNotAllowed",
			"method "+rt.verb+" requires POST")

		return
	}

	if rt.verb == undeleteVerb {
		h.undeleteRole(w, r, rt.project, rt.name)

		return
	}

	writeError(w, http.StatusNotFound, "notFound", "unknown method: "+rt.verb)
}

// orgScopePrefix marks the role scope of an organization. Domain-scoped
// project IDs contain a colon ("example.com:my-project"), so parseRoute
// rejects /v1/projects/ segments with this prefix to keep the scopes disjoint.
const orgScopePrefix = iamdriver.GCPOrgScopePrefix

// orgScope is the role scope of organization org.
func orgScope(org string) string { return orgScopePrefix + org }

// roleParent is the resource-name parent of a role scope: "organizations/{o}"
// for an organization scope, else "projects/{p}".
func roleParent(scope string) string {
	if org, ok := strings.CutPrefix(scope, orgScopePrefix); ok {
		return "organizations/" + org
	}

	return "projects/" + scope
}

// roleScopeOf returns the scope a custom role name ("projects/{p}/roles/{id}"
// or "organizations/{o}/roles/{id}") lives in, or "" for any other name.
func roleScopeOf(roleName string) string {
	if rest, ok := strings.CutPrefix(roleName, "organizations/"); ok {
		if org, _, found := strings.Cut(rest, "/"); found && org != "" {
			return orgScope(org)
		}

		return ""
	}

	return scope.FromPath(roleName)
}

// stripVerb drops a trailing ":method" from a path segment.
func stripVerb(seg string) string {
	name, _, _ := strings.Cut(seg, ":")
	return name
}
