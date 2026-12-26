// Package locks implements the Azure Management Locks ARM REST API
// (Microsoft.Authorization/locks) as a server.Handler. Real
// azure-sdk-for-go armlocks ManagementLocksClient requests pointed at this
// server can CRUD management locks end-to-end, exactly as they hit
// management.azure.com.
//
// Coverage (api-version 2016-09-01 / 2020-05-01):
//
//	PUT    /{scope}/providers/Microsoft.Authorization/locks/{lockName}  : CreateOrUpdate
//	GET    /{scope}/providers/Microsoft.Authorization/locks/{lockName}  : Get
//	DELETE /{scope}/providers/Microsoft.Authorization/locks/{lockName}  : Delete
//	GET    /{scope}/providers/Microsoft.Authorization/locks             : List at scope
//
// {scope} can be a subscription (/subscriptions/{sub}), a resource group
// (/subscriptions/{sub}/resourceGroups/{rg}) or an individual resource
// (.../providers/{ns}/{type}/{name}); the handler treats it as an opaque
// string, so the At{Subscription,ResourceGroup,Resource}Level and ByScope SDK
// variants all route through the same code path.
//
// ENFORCEMENT: this handler owns the CRUD/round-trip surface above and, via
// Enforce, the lock-evaluation policy consumed by the server's pre-dispatch
// gate (server/azure/lockgate.go). A CanNotDelete lock blocks DELETE on its
// scope and everything under it; a ReadOnly lock additionally blocks
// PUT/PATCH/POST (writes and actions). GET/HEAD are always allowed. The gate is
// the single chokepoint applying this to every Azure resource type: no
// per-handler edits. Keeping the method→level policy here (not in the gate)
// keeps all lock semantics cohesive and unit-testable without a server.
//
// The lock records and their rules live in providers/azure/managementlocks,
// behind services/managementlocks/driver.
package locks

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/managementlocks/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	// providerSegment is the lower-case marker searched for in request URLs.
	// SDK URL templates vary in case, so matching always lower-cases the path.
	providerSegment = "/providers/microsoft.authorization/locks"

	// providerSegmentCanonical is embedded in returned resource IDs so SDK
	// consumers see Microsoft's canonical capitalization.
	providerSegmentCanonical = "/providers/Microsoft.Authorization/locks/"

	// armType is the ARM resource type reported on every lock.
	armType = "Microsoft.Authorization/locks"
)

// Backend is what the handler needs of the lock provider: the lock operations,
// and the lookups the enforcement gate makes on other requests.
type Backend interface {
	driver.Locks
	driver.Enforcement
}

// Handler serves Microsoft.Authorization/locks ARM requests from the provider's
// persisted lock store, keyed by (scope, lockName).
type Handler struct {
	store Backend
}

// New returns a locks handler over store.
func New(store Backend) *Handler {
	return &Handler{store: store}
}

// Enforce evaluates the management locks covering a control-plane request and
// reports whether they forbid the given HTTP method.
//
// resourcePath is the request URL path (query already stripped by net/http);
// method is the HTTP verb. A DELETE is blocked by any covering lock (both
// levels block delete) or by any lock on a descendant scope (deleting a
// container that holds a locked child is blocked wholesale, matching Azure). A
// PUT/PATCH/POST (write or action) is blocked only by a ReadOnly lock covering
// the path or an ancestor. GET/HEAD are never passed here by the gate.
//
// It returns the blocking lock's original-cased scope and level plus
// blocked=true; the most specific (longest-scope) blocking lock is chosen so
// the error message names the tightest lock. When no lock blocks, blocked is
// false and the strings are empty. "Most restrictive wins" falls out: a write
// covered by both levels still finds the ReadOnly and blocks.
func (h *Handler) Enforce(resourcePath, method string) (lockedScope, level string, blocked bool) {
	path := normalizeScope(resourcePath)

	switch strings.ToUpper(method) {
	case http.MethodDelete:
		if l, ok := mostSpecificBlocking(h.store.Covering(path), blocksDelete); ok {
			return l.Scope, l.Level, true
		}

		// A delete of a container (RG/subscription/parent resource) is blocked
		// if any lock sits at or below the target; reuse the downward list.
		if l, ok := mostSpecificBlocking(h.store.Under(path), blocksDelete); ok {
			return l.Scope, l.Level, true
		}
	case http.MethodPut, http.MethodPatch, http.MethodPost:
		if l, ok := mostSpecificBlocking(h.store.Covering(path), blocksWrite); ok {
			return l.Scope, l.Level, true
		}
	}

	return "", "", false
}

// blocksDelete reports whether a lock of the given level blocks a DELETE. Both
// levels do.
func blocksDelete(level string) bool {
	return strings.EqualFold(level, driver.LevelCanNotDelete) || strings.EqualFold(level, driver.LevelReadOnly)
}

// blocksWrite reports whether a lock of the given level blocks a
// PUT/PATCH/POST. Only ReadOnly does.
func blocksWrite(level string) bool {
	return strings.EqualFold(level, driver.LevelReadOnly)
}

// mostSpecificBlocking returns the blocking lock with the longest scope (ties
// broken by scope then name for determinism) among those whose level satisfies
// the predicate. The longest scope is the tightest lock, giving the most
// faithful error message.
func mostSpecificBlocking(candidates []driver.Lock, blocks func(string) bool) (driver.Lock, bool) {
	var (
		best  driver.Lock
		found bool
	)

	for _, l := range candidates {
		if !blocks(l.Level) {
			continue
		}

		if !found || moreSpecific(l, best) {
			best = l
			found = true
		}
	}

	return best, found
}

// moreSpecific reports whether lock a should be preferred over b as the named
// blocking lock: a longer scope wins; equal-length scopes break to the
// lexicographically smaller (scope, name) so the choice is stable.
func moreSpecific(a, b driver.Lock) bool {
	if len(a.Scope) != len(b.Scope) {
		return len(a.Scope) > len(b.Scope)
	}

	if a.Scope != b.Scope {
		return a.Scope < b.Scope
	}

	return a.Name < b.Name
}

// Matches reports whether the handler serves r.
func (h *Handler) Matches(r *http.Request) bool {
	return h.claims(r)
}

// claims accepts any path carrying the /providers/Microsoft.Authorization/locks
// segment (case-insensitive), whether a collection URL or a named lock. It does
// not claim sibling Microsoft.Authorization resources such as roleAssignments or
// roleDefinitions; those keep their own handler.
func (*Handler) claims(r *http.Request) bool {
	_, _, ok := parseLockPath(r.URL.Path)

	return ok
}

// Routes declares the ARM resource types the handler serves.
func (h *Handler) Routes() []server.Route {
	return server.ARMRoutes("Microsoft.Authorization", h.claims, "locks")
}

// ServeHTTP routes by whether the URL names a lock (CRUD) or is a collection
// (list), then by HTTP verb.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	scope, name, ok := parseLockPath(r.URL.Path)
	if !ok {
		azurearm.WriteError(w, http.StatusBadRequest, "InvalidPath", "malformed management-lock path")
		return
	}

	if name == "" {
		h.list(w, r, scope)
		return
	}

	switch r.Method {
	case http.MethodPut:
		h.createOrUpdate(w, r, scope, name)
	case http.MethodGet:
		h.get(w, r, scope, name)
	case http.MethodDelete:
		h.delete(w, r, scope, name)
	default:
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
	}
}

func (h *Handler) createOrUpdate(w http.ResponseWriter, r *http.Request, scope, name string) {
	var req lockRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	l, created, err := h.store.CreateOrUpdateLock(r.Context(), driver.Lock{
		Scope: scope, Name: name, Level: req.Properties.Level, Notes: req.Properties.Notes,
	})
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}

	azurearm.WriteJSON(w, status, toResponse(*l))
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request, lockScope, name string) {
	l, err := h.store.GetLock(r.Context(), lockScope, name)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toResponse(*l))
}

func (h *Handler) delete(w http.ResponseWriter, r *http.Request, lockScope, name string) {
	existed, err := h.store.DeleteLock(r.Context(), lockScope, name)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	// ARM DELETE is idempotent: a removed lock returns 200 OK, a missing one
	// 204 No Content. The armlocks client accepts both.
	if existed {
		w.WriteHeader(http.StatusOK)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request, scope string) {
	if r.Method != http.MethodGet {
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
		return
	}

	// $filter=atScope() asks for the locks that apply at the scope: the ones
	// on it and on every scope above it. Without it the listing is the scope
	// and everything below it.
	list := h.store.ListLocks
	if isAtScopeFilter(r.URL.Query().Get("$filter")) {
		list = h.store.ListLocksAtScope
	}

	stored, err := list(r.Context(), scope)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := listResponse{Value: make([]lockResponse, 0, len(stored))}
	for i := range stored {
		out.Value = append(out.Value, toResponse(stored[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

// parseLockPath splits a management-lock URL into (scope, lockName).
//
//   - scope is everything before /providers/Microsoft.Authorization/locks,
//     normalized to a path-rooted string with any trailing slash trimmed.
//   - lockName is the segment after the marker, or "" for a collection (list).
//
// Returns ok=false when the path does not carry the locks segment or names a
// sub-resource the API does not model.
func parseLockPath(urlPath string) (scope, name string, ok bool) {
	lower := strings.ToLower(urlPath)

	idx := strings.Index(lower, providerSegment)
	if idx < 0 {
		return "", "", false
	}

	scope = normalizeScope(urlPath[:idx])

	rest := strings.TrimRight(urlPath[idx+len(providerSegment):], "/")
	if rest == "" {
		return scope, "", true
	}

	if rest[0] != '/' {
		// e.g. a hypothetical ".../locksomething" resource type: not ours.
		return "", "", false
	}

	name = rest[1:]
	if name == "" || strings.Contains(name, "/") {
		return "", "", false
	}

	return scope, name, true
}

// normalizeScope canonicalizes the chunk of the URL that precedes the locks
// segment into a single-slash, path-rooted string. Empty segments are dropped,
// so a leading slash is guaranteed and any doubled slash is collapsed.
//
// Collapsing matters for cross-variant addressing: the armlocks *ByScope
// methods build the path as "/{scope}/providers/..." where {scope} already
// carries its own leading slash, producing a doubled leading slash; the
// *AtResourceLevel methods leave an empty {parentResourcePath} segment,
// producing an internal doubled slash. Both must reduce to the same key as the
// caller's logical scope so a lock created via one variant is found, listed and
// deleted via the others.
func normalizeScope(raw string) string {
	segs := strings.Split(raw, "/")
	kept := make([]string, 0, len(segs))

	for _, s := range segs {
		if s != "" {
			kept = append(kept, s)
		}
	}

	if len(kept) == 0 {
		return "/"
	}

	return "/" + strings.Join(kept, "/")
}

// isAtScopeFilter reports a $filter of atScope(), the one lock filter ARM
// defines.
func isAtScopeFilter(filter string) bool {
	return strings.EqualFold(strings.ReplaceAll(filter, " ", ""), "atScope()")
}

// MoveTree moves the locks on a resource that moved to another resource group,
// and on anything nested under it, along with it (resourcegroups.IDRekeyer).
func (h *Handler) MoveTree(mv scope.Move) {
	h.store.MoveTree(mv)
}
