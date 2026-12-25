// Package iam implements the Azure Microsoft.Authorization ARM REST API as
// a server.Handler. Real azure-sdk-for-go armauthorization clients pointed
// at this server can CRUD RoleDefinitions and RoleAssignments end-to-end.
//
// Coverage (api-version 2022-04-01):
//
//	PUT    /{scope}/providers/Microsoft.Authorization/roleDefinitions/{id}   : CreateOrUpdate
//	GET    /{scope}/providers/Microsoft.Authorization/roleDefinitions/{id}   : Get
//	DELETE /{scope}/providers/Microsoft.Authorization/roleDefinitions/{id}   : Delete
//	GET    /{scope}/providers/Microsoft.Authorization/roleDefinitions        : List
//	PUT    /{scope}/providers/Microsoft.Authorization/roleAssignments/{id}   : Create
//	GET    /{scope}/providers/Microsoft.Authorization/roleAssignments/{id}   : Get
//	DELETE /{scope}/providers/Microsoft.Authorization/roleAssignments/{id}   : Delete
//	GET    /{scope}/providers/Microsoft.Authorization/roleAssignments        : List at scope
//
// Scope can be subscription, resource-group, resource, or
// management-group: anything that appears before /providers/Microsoft.Authorization
// in the URL. The handler treats it as an opaque string.
//
// RoleDefinitions back through the shared iamdriver.IAM (each Azure role
// definition is stored as a driver Role with AssumeRolePolicyDoc holding the
// ARM properties JSON). RoleAssignments back through the Azure IAM mock's
// RoleAssignment* methods (see Driver below): Azure's RoleAssignment shape
// (principal + role + scope) does not map onto the AWS-shaped driver
// interface, so those methods live on the concrete mock instead.
package iam

import (
	"context"
	"net/http"
	"strings"
	"sync"

	azureiam "github.com/stackshy/cloudemu/v2/providers/azure/iam"
	"github.com/stackshy/cloudemu/v2/server"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Driver is what this handler needs from its backing IAM mock: the
// AWS-shaped RoleDefinition surface (iamdriver.IAM, shared across all three
// clouds) plus the Azure-specific RoleAssignment surface that has no
// AWS-shaped equivalent. The only production implementation is
// *azureiam.Mock (providers/azure/iam), which persists role assignments
// alongside every other IAM state so they survive a snapshot/restore.
type Driver interface {
	iamdriver.IAM

	PutRoleAssignment(ctx context.Context, cfg *azureiam.RoleAssignmentConfig) (*azureiam.RoleAssignmentInfo, bool, error)
	GetRoleAssignment(ctx context.Context, id string) (*azureiam.RoleAssignmentInfo, error)
	DeleteRoleAssignment(ctx context.Context, id string) (*azureiam.RoleAssignmentInfo, error)
	ListRoleAssignments(ctx context.Context) ([]azureiam.RoleAssignmentInfo, error)
	RoleAssignmentsForRoleDefinition(ctx context.Context, roleDefinitionGUID string) ([]azureiam.RoleAssignmentInfo, error)
	PurgeResourceGroup(ctx context.Context, subscription, resourceGroup string) error
}

// PurgeResourceGroup deletes every role assignment scoped at or under
// subscription/resourceGroup, backing the resource-group cascade delete. Deny
// assignments are read-only system state and are not touched.
func (h *Handler) PurgeResourceGroup(ctx context.Context, subscription, resourceGroup string) error {
	return h.iam.PurgeResourceGroup(ctx, subscription, resourceGroup)
}

// orphanDeleter is the optional driver capability MoveTree uses.
// *providers/azure/iam.Mock implements it.
type orphanDeleter interface {
	DeleteRoleAssignmentsUnder(id string)
}

// MoveTree deletes the role assignments scoped at a resource that moved to
// another resource group, and under it (resourcegroups.IDRekeyer). Azure does
// not move role assignments with a resource: they are orphaned and removed.
func (h *Handler) MoveTree(mv scope.Move) {
	if d, ok := h.iam.(orphanDeleter); ok {
		d.DeleteRoleAssignmentsUnder(mv.ResourceID)
	}
}

const (
	// providerSegment is the lower-case marker we search for in URLs.
	// Real SDKs vary in case, so URL matching always lower-cases the path.
	providerSegment       = "/providers/microsoft.authorization/"
	roleDefinitionsSuffix = "roledefinitions"
	roleAssignmentsSuffix = "roleassignments"

	// providerSegmentCanonical is the cased segment we embed in returned
	// resource IDs so SDK consumers see Microsoft's canonical capitalization
	// (some downstream tooling does case-sensitive checks on the id field).
	providerSegmentCanonical = "/providers/Microsoft.Authorization/"
	roleDefinitionsCanonical = "roleDefinitions"
	roleAssignmentsCanonical = "roleAssignments"
)

// Handler serves Microsoft.Authorization ARM RBAC requests.
type Handler struct {
	// router is the ARM router a role assignment reads its scope resource
	// through (SetRouter); nil skips the scope-existence check.
	router http.Handler

	// defMu serializes role definition writes so the roleName uniqueness check
	// and the write are one step.
	defMu sync.Mutex

	iam      Driver
	builtins map[string]roleDefinitionProperties
}

// New returns a handler backed by drv for both role definitions and role
// assignments, with the well-known built-in role definitions seeded so
// RoleAssignments can reference them by their fixed GUIDs.
func New(drv Driver) *Handler {
	return &Handler{
		iam:      drv,
		builtins: builtInRoleDefinitions(),
	}
}

// Matches reports whether the handler serves r.
func (h *Handler) Matches(r *http.Request) bool {
	return h.claims(r)
}

// claims accepts any path containing /providers/Microsoft.Authorization/
// followed by roleDefinitions or roleAssignments. Comparisons are
// case-insensitive because Azure SDK URL templates sometimes lower-case the
// resource type.
func (*Handler) claims(r *http.Request) bool {
	lower := strings.ToLower(r.URL.Path)

	idx := strings.Index(lower, providerSegment)
	if idx < 0 {
		return false
	}

	kind, _, _ := strings.Cut(lower[idx+len(providerSegment):], "/")

	// Exact resource-type match: roleAssignmentSchedules, roleEligibility* and
	// the like share a prefix but are different ARM resources this handler does
	// not serve, so they fall through to the dispatcher's not-implemented reply.
	switch kind {
	case roleDefinitionsSuffix, roleAssignmentsSuffix, denyAssignmentsSuffix, classicAdministratorsSuffix, permissionsSuffix:
		return true
	default:
		return false
	}
}

// Routes declares the ARM resource types the handler serves.
func (h *Handler) Routes() []server.Route {
	return server.ARMRoutes("Microsoft.Authorization", h.claims,
		roleDefinitionsSuffix,
		roleAssignmentsSuffix,
		denyAssignmentsSuffix,
		classicAdministratorsSuffix,
		permissionsSuffix,
	)
}

// SetRouter installs the ARM router used to confirm that the resource a role
// assignment is scoped to exists.
func (h *Handler) SetRouter(router http.Handler) {
	h.router = router
}

// ServeHTTP routes by resource type (definitions vs assignments) and HTTP verb.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	scope, kind, id, ok := parseAuthPath(r.URL.Path)
	if !ok {
		writeARMError(w, http.StatusBadRequest, "InvalidPath",
			"malformed Microsoft.Authorization path")
		return
	}

	switch kind {
	case roleDefinitionsSuffix:
		h.serveRoleDefinitions(w, r, scope, id)
	case roleAssignmentsSuffix:
		h.serveRoleAssignments(w, r, scope, id)
	case denyAssignmentsSuffix:
		serveDenyAssignments(w, r, id)
	case classicAdministratorsSuffix:
		serveClassicAdministrators(w, r, id)
	case permissionsSuffix:
		servePermissions(w, r, id)
	default:
		writeARMError(w, http.StatusNotFound, "ResourceNotFound",
			"unknown Microsoft.Authorization resource: "+kind)
	}
}

// parseAuthPath splits a Microsoft.Authorization URL into (scope, kind, id).
//
//   - scope is everything before "/providers/Microsoft.Authorization/": the
//     RBAC scope (subscription, resource group, resource, management group, …),
//     normalized to start with a leading "/" and with any trailing slash trimmed.
//   - kind is "roledefinitions" or "roleassignments" (lower-case).
//   - id is the {id} segment, or "" for a collection (list) request.
//
// Returns ok=false if the path doesn't match the expected shape.
func parseAuthPath(urlPath string) (scope, kind, id string, ok bool) {
	lower := strings.ToLower(urlPath)

	idx := strings.Index(lower, providerSegment)
	if idx < 0 {
		return "", "", "", false
	}

	scope = normalizeScope(urlPath[:idx])

	tail := strings.TrimRight(urlPath[idx+len(providerSegment):], "/")
	parts := strings.SplitN(tail, "/", 2) //nolint:mnd // splitting "kind/id" at most once
	kind = strings.ToLower(parts[0])

	if len(parts) > 1 {
		id = parts[1]
	}

	return scope, kind, id, true
}

// normalizeScope canonicalizes the chunk of an ARM URL that precedes the
// /providers/Microsoft.Authorization/ segment: exactly one leading slash, so a
// scope reads "/subscriptions/..." even when a client sends
// "//subscriptions/..." (azurerm does); the empty path becomes "/".
func normalizeScope(raw string) string {
	return azureiam.CanonicalScope(raw)
}
