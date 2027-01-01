// Package identity implements OCI's Identity and Access Management REST API
// as a server.Handler. It serves the /20160918 identity surface: users,
// groups, group memberships, dynamic groups, statement policies and the
// compartment tree.
//
// Coverage:
//
//	POST   /20160918/users                                  CreateUser
//	GET    /20160918/users?compartmentId=…                  ListUsers
//	GET    /20160918/users/{userId}                         GetUser
//	PUT    /20160918/users/{userId}                         UpdateUser
//	DELETE /20160918/users/{userId}                         DeleteUser
//	POST   /20160918/users/{userId}/apiKeys                 UploadApiKey
//	GET    /20160918/users/{userId}/apiKeys                 ListApiKeys
//	DELETE /20160918/users/{userId}/apiKeys/{fingerprint}   DeleteApiKey
//	POST   /20160918/groups                                 CreateGroup
//	GET    /20160918/groups?compartmentId=…                 ListGroups
//	GET/PUT/DELETE /20160918/groups/{groupId}               Get/Update/DeleteGroup
//	POST   /20160918/userGroupMemberships                   AddUserToGroup
//	GET    /20160918/userGroupMemberships?compartmentId=…   ListUserGroupMemberships
//	GET    /20160918/userGroupMemberships/{id}              GetUserGroupMembership
//	DELETE /20160918/userGroupMemberships/{id}              RemoveUserFromGroup
//	POST   /20160918/dynamicGroups                          CreateDynamicGroup
//	GET    /20160918/dynamicGroups?compartmentId=…          ListDynamicGroups
//	GET/PUT/DELETE /20160918/dynamicGroups/{dynamicGroupId} Get/Update/DeleteDynamicGroup
//	POST   /20160918/policies                               CreatePolicy
//	GET    /20160918/policies?compartmentId=…               ListPolicies
//	GET/PUT/DELETE /20160918/policies/{policyId}            Get/Update/DeletePolicy
//	POST   /20160918/compartments                           CreateCompartment
//	GET    /20160918/compartments?compartmentId=…           ListCompartments
//	GET/PUT/DELETE /20160918/compartments/{id}              Get/Update/DeleteCompartment
//
// Two operations are claimed only to disclose themselves, answering 501 rather
// than the misleading 404 an unclaimed path would get:
//
//	POST /20160918/compartments/{id}/actions/moveCompartment   MoveCompartment
//	ANY  /20181025/quotas…                                     the Quotas API
//
// The Identity API shares the 20160918 version prefix with OCI Core, so
// The route claims only the six identity collections and leaves the rest of
// that prefix to the compute and networking handlers. Nothing else claims
// 20181025, which OCI reserves for Limits and Quotas.
package identity

import (
	"net/http"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

const pathPrefix = "/20160918/"

// quotasPath is the OCI Quotas surface, which CloudEmu discloses rather than
// serves: the emulator enforces no quotas or limits.
const quotasPath = "/20181025/quotas"

// The action shape /{collection}/{id}/actions/{action}.
const (
	segActions            = "actions"
	actionMoveCompartment = "moveCompartment"
)

// The identity collections this handler owns.
const (
	segUsers         = "users"
	segGroups        = "groups"
	segMemberships   = "userGroupMemberships"
	segDynamicGroups = "dynamicGroups"
	segPolicies      = "policies"
	segCompartments  = "compartments"
)

// Resource kinds, as they appear in error messages and work requests.
const (
	kindUser         = "user"
	kindGroup        = "group"
	kindMembership   = "user group membership"
	kindDynamicGroup = "dynamic group"
	kindPolicy       = "policy"
	kindCompartment  = "compartment"
)

// Handler serves OCI Identity requests against the IAM driver.
//
// The portable IAM interface keys resources by name, lists them unscoped and
// models policies as JSON documents, so every endpoint here is served through
// the OCI capabilities the driver may implement; a driver that implements none
// answers 501 rather than a wrong shape.
type Handler struct {
	identity      iamdriver.OCIIdentity
	dynamicGroups iamdriver.OCIDynamicGroups
	compartments  iamdriver.OCICompartments
	policies      iamdriver.OCIStatementPolicies
	apiKeys       iamdriver.OCIAPIKeys
}

// New returns an Identity handler backed by drv, discovering the OCI-shaped
// capabilities by type assertion.
func New(drv iamdriver.IAM) *Handler {
	h := &Handler{}
	h.identity, _ = drv.(iamdriver.OCIIdentity)
	h.dynamicGroups, _ = drv.(iamdriver.OCIDynamicGroups)
	h.compartments, _ = drv.(iamdriver.OCICompartments)
	h.policies, _ = drv.(iamdriver.OCIStatementPolicies)
	h.apiKeys, _ = drv.(iamdriver.OCIAPIKeys)

	return h
}

// Routes declares the six identity collections, each item and its actions, the
// API keys of a user, and the Quotas API.
func (*Handler) Routes() []server.Route {
	collections := []string{segUsers, segGroups, segMemberships, segDynamicGroups, segPolicies, segCompartments}

	const perCollection = 2

	routes := make([]server.Route, 0, perCollection*(len(collections)+1))
	routes = append(routes,
		server.Route{Service: "limits", Match: server.Match{Template: quotasPath + "/**"}},
		server.Route{Service: routeService, Match: server.Match{Template: pathPrefix + segUsers + "/{id}/" + segAPIKeys + "/{fingerprint?}"}},
	)

	for _, c := range collections {
		base := pathPrefix + c
		routes = append(routes,
			server.Route{Service: routeService, Match: server.Match{Template: base + "/{id?}"}},
			server.Route{Service: routeService, Match: server.Match{Template: base + "/{id}/" + segActions + "/{action}"}},
		)
	}

	return server.WithCodec(ocirest.OCI, routes)
}

// routeService is the OCI service the identity routes belong to.
const routeService = "identity"

// ServeHTTP routes by collection, then by URL shape and HTTP verb.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if isQuotasPath(r.URL.Path) {
		ocirest.WriteDriverError(w, r, notEmulated("the Quotas API",
			"CloudEmu emulates control surfaces and enforces no quotas or limits"))

		return
	}

	if userID, fp, ok := apiKeyRoute(r.URL.Path); ok {
		h.routeAPIKey(w, r, userID, fp)
		return
	}

	collection, id, action, ok := parseRoute(r.URL.Path)
	if !ok {
		ocirest.WriteDriverError(w, r, cerrors.New(cerrors.InvalidArgument, "malformed identity path"))
		return
	}

	if action != "" {
		routeAction(w, r, collection, action)
		return
	}

	switch collection {
	case segUsers:
		h.routePrincipal(w, r, kindUser, id)
	case segGroups:
		h.routePrincipal(w, r, kindGroup, id)
	case segMemberships:
		h.routeMembership(w, r, id)
	case segDynamicGroups:
		h.routeDynamicGroup(w, r, id)
	case segPolicies:
		h.routePolicy(w, r, id)
	case segCompartments:
		h.routeCompartment(w, r, id)
	default:
		ocirest.WriteDriverError(w, r, cerrors.NewReason(cerrors.NotFound, ocirest.ReasonNotFound, "unknown identity resource: "+collection))
	}
}

// parseRoute splits /20160918/{collection}[/{id}[/actions/{action}]].
func parseRoute(urlPath string) (collection, id, action string, ok bool) {
	if !strings.HasPrefix(urlPath, pathPrefix) {
		return "", "", "", false
	}

	parts := strings.Split(strings.Trim(strings.TrimPrefix(urlPath, pathPrefix), "/"), "/")

	switch len(parts) {
	case 1:
		return parts[0], "", "", parts[0] != ""
	case 2: //nolint:mnd // a collection plus one resource id
		return parts[0], parts[1], "", parts[1] != ""
	case 4: //nolint:mnd // a collection, a resource id and an action
		return parts[0], parts[1], parts[3], parts[2] == segActions && parts[1] != "" && parts[3] != ""
	default:
		return "", "", "", false
	}
}

// isQuotasPath reports whether the request is for the OCI Quotas API.
func isQuotasPath(urlPath string) bool {
	return urlPath == quotasPath || strings.HasPrefix(urlPath, quotasPath+"/")
}

// routeAction answers the /{id}/actions/{action} shapes. CloudEmu serves none
// of them; moveCompartment discloses itself rather than reading as a 404.
func routeAction(w http.ResponseWriter, r *http.Request, collection, action string) {
	if collection == segCompartments && action == actionMoveCompartment {
		ocirest.WriteDriverError(w, r, notEmulated("MoveCompartment",
			"CloudEmu never reparents a compartment; create it under the parent it belongs to"))

		return
	}

	ocirest.WriteDriverError(w, r, cerrors.NewReason(cerrors.NotFound, ocirest.ReasonNotFound, "unknown identity action: "+action))
}

// notEmulated reports an OCI operation this emulator deliberately does not
// serve, the way the driver's unsupported operations report themselves.
func notEmulated(operation, instead string) error {
	return cerrors.Newf(cerrors.Unimplemented, "%s is not emulated: %s", operation, instead)
}

// collectionOps is what one identity collection serves. A nil update means the
// collection has no PUT.
type collectionOps struct {
	kind   string
	create func(http.ResponseWriter, *http.Request)
	list   func(http.ResponseWriter, *http.Request)
	get    func(http.ResponseWriter, *http.Request, string)
	update func(http.ResponseWriter, *http.Request, string)
	remove func(http.ResponseWriter, *http.Request, string)
}

// route dispatches a collection by URL shape and HTTP verb.
func (o *collectionOps) route(w http.ResponseWriter, r *http.Request, id string) {
	switch {
	case id == "" && r.Method == http.MethodPost:
		o.create(w, r)
	case id == "" && r.Method == http.MethodGet:
		o.list(w, r)
	case id == "":
		methodNotAllowed(w, r, o.kind)
	case r.Method == http.MethodGet:
		o.get(w, r, id)
	case r.Method == http.MethodPut && o.update != nil:
		o.update(w, r, id)
	case r.Method == http.MethodDelete:
		o.remove(w, r, id)
	default:
		methodNotAllowed(w, r, o.kind)
	}
}

// methodNotAllowed answers a verb the collection does not serve.
func methodNotAllowed(w http.ResponseWriter, r *http.Request, kind string) {
	ocirest.WriteDriverError(w, r, cerrors.NewReason(cerrors.Unimplemented, ocirest.ReasonMethodNotAllowed,
		"unsupported method "+r.Method+" on "+kind))
}

// capabilityMissing answers a driver that does not model the OCI resource.
func capabilityMissing(w http.ResponseWriter, r *http.Request, kind string) {
	ocirest.WriteDriverError(w, r, cerrors.New(cerrors.Unimplemented, "the configured IAM driver does not model the OCI "+kind))
}

// paginate applies OCI's page/limit window and returns the token for the next
// page, which is empty on the last one.
func paginate[T any](items []T, r *http.Request) (window []T, next string) {
	offset := 0
	if n, err := strconv.Atoi(ocirest.Page(r)); err == nil && n > 0 {
		offset = n
	}

	if offset >= len(items) {
		// items[:0] rather than nil: an empty page is [] on the wire, not null.
		return items[:0], ""
	}

	end := min(offset+ocirest.Limit(r), len(items))
	if end < len(items) {
		next = strconv.Itoa(end)
	}

	return items[offset:end], next
}

// writeNamedList converts infos to their wire shape, keeps only those named by
// the name query parameter when it is present (OCI matches it exactly, before
// pagination), and writes one page of the result.
func writeNamedList[I, R any](
	w http.ResponseWriter, r *http.Request, infos []I, nameOf func(*I) string, toResource func(*I) R,
) {
	name := r.URL.Query().Get("name")
	out := make([]R, 0, len(infos))

	for i := range infos {
		if name != "" && nameOf(&infos[i]) != name {
			continue
		}

		out = append(out, toResource(&infos[i]))
	}

	writeList(w, r, out)
}

// writeList writes one page of a list response.
func writeList[T any](w http.ResponseWriter, r *http.Request, items []T) {
	window, next := paginate(items, r)

	ocirest.SetNextPage(w, next)
	ocirest.WriteJSON(w, r, http.StatusOK, window)
}
