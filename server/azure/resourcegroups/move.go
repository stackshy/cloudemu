package resourcegroups

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// moveOperationPrefix marks the operation id of a move or validation, so it
// never shares an id with a group delete, whose id is the group's name.
const moveOperationPrefix = "move-"

// maxMoveResources is the most resources one moveResources or
// validateMoveResources request may list. Resource Manager rejects a larger
// request up front.
const maxMoveResources = 800

// Error codes the move endpoints answer with.
const (
	codeInvalidMove        = "InvalidResourceMoveRequest"
	codeMoveNotSupported   = "ResourceMoveNotSupported"
	codeMoveValidation     = "ResourceMoveProviderValidationFailed"
	codeResourceNotFound   = "ResourceNotFound"
	codeGroupNotFound      = "ResourceGroupNotFound"
	codeMethodNotAllowed   = "MethodNotAllowed"
	codeScopeLocked        = "ScopeLocked"
	msgGroupNotFoundPrefix = "Resource group '"
	msgGroupNotFoundSuffix = "' could not be found."
)

// MoveTarget is the resource group a moveResources request re-homes resources
// into. The subscription may differ from the source's.
type MoveTarget struct {
	Subscription  string
	ResourceGroup string
}

// ResourceMover re-scopes the resources one service handler owns into another
// resource group, backing POST .../resourceGroups/{rg}/moveResources and
// validateMoveResources. Moving a resource changes its id (the resource group
// segment, and the subscription on a cross-subscription move); its name,
// location and properties stay as they are, and its child resources move with
// it.
//
// Every registered handler that implements it is collected by CollectMovers,
// so a new service joins the move by implementing the methods. A resource no
// mover owns is reported as ResourceMoveNotSupported rather than silently
// skipped.
type ResourceMover interface {
	// CheckMove reports whether id names an existing top-level resource this
	// handler owns. owned is false when the id is not this handler's or the
	// resource does not exist. A non-nil err means the handler owns the
	// resource but it cannot move to target, for example because a resource of
	// the same name already exists there.
	CheckMove(ctx context.Context, id string, target MoveTarget) (owned bool, err error)
	// MoveResource re-scopes id into target. CheckMove has already accepted it.
	MoveResource(ctx context.Context, id string, target MoveTarget) error
}

// LockChecker reports whether a management lock blocks method on
// resourcePath. *locks.Handler implements it.
type LockChecker interface {
	Enforce(resourcePath, method string) (lockedScope, level string, blocked bool)
}

// SetLockChecker wires the management locks a move honors beyond the source
// group, which the server's lock gate already covers: a read-only lock on the
// target group, or on its subscription, blocks the move, as it does in Azure.
// A lock on a listed resource does not; it moves with the resource.
func (h *Handler) SetLockChecker(locks LockChecker) {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.locks = locks
}

// MoveObserver is told, after each resource moves, which resource moved and
// from which group root to which.
type MoveObserver func(mv scope.Move)

// SetMoveObserver wires the hook the server uses to re-key what it keeps by
// resource id (unmodeled properties, locks, scope tags) when a resource moves.
func (h *Handler) SetMoveObserver(observe MoveObserver) {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.moveObserver = observe
}

// IDRekeyer is implemented by a handler that keeps state keyed by the id of
// a resource it does not own, such as an extension resource (a lock, a
// diagnostic setting) attached to it. MoveTree moves that state, for the
// resource and every id nested under it, into the resource's new group.
type IDRekeyer interface {
	MoveTree(mv scope.Move)
}

// CollectRekeyers returns every handler in handlers that implements
// IDRekeyer, in registration order.
func CollectRekeyers[H any](handlers []H) []IDRekeyer {
	var out []IDRekeyer

	for _, h := range handlers {
		if k, ok := any(h).(IDRekeyer); ok {
			out = append(out, k)
		}
	}

	return out
}

// CollectMovers returns every handler in handlers that implements
// ResourceMover, in registration order.
func CollectMovers[H any](handlers []H) []ResourceMover {
	var out []ResourceMover

	for _, h := range handlers {
		if m, ok := any(h).(ResourceMover); ok {
			out = append(out, m)
		}
	}

	return out
}

// SetMovers replaces the movers a moveResources request is dispatched to. The
// server calls it once every handler is registered, with CollectMovers'
// result.
func (h *Handler) SetMovers(movers []ResourceMover) {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.movers = movers
}

// moveRequest is the moveResources / validateMoveResources POST body: see
// https://learn.microsoft.com/rest/api/resources/resources/move-resources
// ("ResourcesMoveInfo").
type moveRequest struct {
	Resources           []string `json:"resources"`
	TargetResourceGroup string   `json:"targetResourceGroup"`
}

// moveError is a move request rejected with an ARM error. A non-nil cause is
// a backend fault rather than a refusal; it is answered through WriteCErr.
type moveError struct {
	status int
	code   string
	msg    string
	cause  error
}

// plannedMove pairs one resource id with the mover that owns it and the group
// it moves into.
type plannedMove struct {
	id     string
	mover  ResourceMover
	target MoveTarget
}

// serveMove answers moveResources (apply=true) and validateMoveResources
// (apply=false). Both check the same rules; a move then re-scopes every
// listed resource. A rejected request is answered at once with the error, so
// a client's poller never starts; an accepted one gets 202 and a Location the
// SDK polls, which reports success at once because the work already ran.
//
// This differs from Azure in one visible way: Azure accepts most requests
// with 202 and reports a provider validation failure on the poll, so an SDK
// caller sees it from PollUntilDone. Here every failure comes back from the
// Begin call itself.
func (h *Handler) serveMove(w http.ResponseWriter, r *http.Request, sub, name string, apply bool) {
	if r.Method != http.MethodPost {
		azurearm.WriteError(w, http.StatusMethodNotAllowed, codeMethodNotAllowed, "POST required")
		return
	}

	// One move at a time, and no group delete during one: the checks and the
	// re-scope must see the same groups and inventory, the way real ARM locks
	// both groups for the move.
	h.moveMu.Lock()
	defer h.moveMu.Unlock()

	if !h.store.Exists(sub, name) {
		azurearm.WriteError(w, http.StatusNotFound, codeGroupNotFound, msgGroupNotFoundPrefix+name+msgGroupNotFoundSuffix)
		return
	}

	var req moveRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	plan, merr := h.planMove(r.Context(), sub, name, &req)
	if merr != nil {
		writeMoveError(w, merr)
		return
	}

	if apply {
		if err := h.runMove(r.Context(), sub, name, plan); err != nil {
			azurearm.WriteCErr(w, err)
			return
		}
	}

	// Record the outcome so the poll finds it: Azure answers a finished move
	// or validation with 204 No Content.
	opID := moveOperationPrefix + idgen.UUID()
	h.recordOp(sub, opID, operation{status: http.StatusNoContent})

	w.Header().Set("Location", absoluteURL(r, "/subscriptions/"+sub+"/operationresults/"+opID))
	w.Header().Set("Retry-After", "0")
	w.WriteHeader(http.StatusAccepted)
}

// planMove checks a move request and pairs every listed resource with the
// mover that owns it.
func (h *Handler) planMove(ctx context.Context, sub, group string, req *moveRequest) ([]plannedMove, *moveError) {
	target, merr := h.checkTarget(sub, group, req)
	if merr != nil {
		return nil, merr
	}

	if merr := checkMoveIDs(sub, group, req.Resources); merr != nil {
		return nil, merr
	}

	h.mu.RLock()
	movers, locks := h.movers, h.locks
	h.mu.RUnlock()

	if merr := checkMoveLocks(locks, req.TargetResourceGroup); merr != nil {
		return nil, merr
	}

	plan := make([]plannedMove, 0, len(req.Resources))

	for _, raw := range req.Resources {
		// Movers parse ids with the keywords spelled the way ARM emits them,
		// so hand them that spelling whatever casing or slashes the request
		// used.
		id := canonicalResourceID(raw)

		mover, merr := h.ownerOf(ctx, movers, id, target, group)
		if merr != nil {
			return nil, merr
		}

		plan = append(plan, plannedMove{id: id, mover: mover, target: target})
	}

	return plan, nil
}

// checkTarget validates the request's resource count and target group.
func (h *Handler) checkTarget(sub, group string, req *moveRequest) (MoveTarget, *moveError) {
	switch {
	case len(req.Resources) == 0:
		return MoveTarget{}, invalidMove("The request must list at least one resource to move.")
	case len(req.Resources) > maxMoveResources:
		return MoveTarget{}, invalidMove(fmt.Sprintf("A single move request cannot list more than %d resources.",
			maxMoveResources))
	}

	target, ok := parseGroupID(req.TargetResourceGroup)
	if !ok {
		return MoveTarget{}, invalidMove("The target resource group '" + req.TargetResourceGroup +
			"' is not a valid resource group id. Expected '/subscriptions/{subscriptionId}/resourceGroups/{name}'.")
	}

	if strings.EqualFold(target.Subscription, sub) && strings.EqualFold(target.ResourceGroup, group) {
		return MoveTarget{}, invalidMove("The source and target resource groups are the same.")
	}

	stored, ok := h.store.Get(target.Subscription, target.ResourceGroup)
	if !ok {
		return MoveTarget{}, &moveError{
			status: http.StatusNotFound, code: codeGroupNotFound,
			msg: msgGroupNotFoundPrefix + target.ResourceGroup + msgGroupNotFoundSuffix,
		}
	}

	// Moved resources take the group's own spelling of its subscription and
	// name, not the request's, the way ARM reports a group by its canonical id.
	if id, _ := stored["id"].(string); id != "" {
		if canonical, ok := parseGroupID(id); ok {
			target = canonical
		}
	}

	return target, nil
}

// checkMoveIDs checks that every id is a top-level resource in the source
// group, listed once. Child resources move with their parent and cannot be
// moved on their own.
func checkMoveIDs(sub, group string, ids []string) *moveError {
	seen := make(map[string]bool, len(ids))

	for _, id := range ids {
		rid, ok := parseResourceID(id)
		if !ok {
			return invalidMove("'" + id + "' is not a valid resource id.")
		}

		if !strings.EqualFold(rid.subscription, sub) || !strings.EqualFold(rid.group, group) {
			return invalidMove("The resource '" + id + "' is not in the source resource group '" + group +
				"'. The resources being moved must all be in the same source resource group.")
		}

		if rid.child {
			return invalidMove("The resource '" + id + "' is a child resource. Only top-level resources can be " +
				"moved; child resources move with their parent.")
		}

		key := strings.ToLower(strings.Trim(id, "/"))
		if seen[key] {
			return invalidMove("The resource '" + id + "' is listed more than once.")
		}

		seen[key] = true
	}

	return nil
}

// checkMoveLocks rejects a move into a target group that a write-blocking
// (read-only) lock covers, at the group or its subscription. A read-only lock
// on the source group is enforced by the server's lock gate on the POST
// itself. A lock on a listed resource does not block the move: Azure moves a
// read-only-locked resource, and the lock moves with it.
func checkMoveLocks(locks LockChecker, target string) *moveError {
	if locks == nil {
		return nil
	}

	lockedScope, _, blocked := locks.Enforce(target, http.MethodPut)
	if !blocked {
		return nil
	}

	return &moveError{
		status: http.StatusConflict, code: codeScopeLocked,
		msg: "The scope '" + target + "' cannot perform 'write' operation because the following scope(s) are " +
			"locked: '" + lockedScope + "'. Please remove the lock and try again.",
	}
}

// ownerOf returns the mover that owns id. A resource no mover owns is either
// unsupported (the inventory still lists it) or missing.
func (h *Handler) ownerOf(
	ctx context.Context, movers []ResourceMover, id string, target MoveTarget, group string,
) (ResourceMover, *moveError) {
	for _, m := range movers {
		owned, err := m.CheckMove(ctx, id, target)
		if err != nil {
			return nil, refusal(err)
		}

		if owned {
			return m, nil
		}
	}

	if h.inInventory(ctx, id) {
		return nil, &moveError{
			status: http.StatusConflict, code: codeMoveNotSupported,
			msg: "The resource '" + id + "' cannot be moved: the emulator does not support moving this resource type.",
		}
	}

	return nil, &moveError{
		status: http.StatusNotFound, code: codeResourceNotFound,
		msg: "The Resource '" + id + "' under resource group '" + group + "' was not found.",
	}
}

// inInventory reports whether the cross-service inventory lists id. The
// inventory stamps every row with the emulator's own subscription rather than
// the caller's, so ids compare from their resource-group segment on. A nil
// engine (discovery not wired) lists nothing.
func (h *Handler) inInventory(ctx context.Context, id string) bool {
	if h.engine == nil {
		return false
	}

	all, err := h.engine.ListAll(ctx)
	if err != nil {
		return false
	}

	want := groupScoped(id)

	for i := range all {
		if strings.EqualFold(groupScoped(all[i].ARN), want) {
			return true
		}
	}

	return false
}

// groupScoped returns id from its resourceGroups segment on, lower-cased, or
// "" when id has no such segment.
func groupScoped(id string) string {
	lower := strings.ToLower(id)

	i := strings.Index(lower, "/resourcegroups/")
	if i < 0 {
		return ""
	}

	return lower[i:]
}

// runMove re-scopes every planned resource in order. Like real ARM, a failure
// stops the move: resources already moved stay in the target group and the
// rest stay in the source group. After each resource moves, the move observer
// re-keys what the server keeps by resource id (unmodeled properties, locks,
// scope tags) from the old id to the new one.
func (h *Handler) runMove(ctx context.Context, sub, group string, plan []plannedMove) error {
	h.mu.RLock()
	observe := h.moveObserver
	h.mu.RUnlock()

	for _, p := range plan {
		if err := p.mover.MoveResource(ctx, p.id, p.target); err != nil {
			return err
		}

		if observe == nil {
			continue
		}

		observe(scope.Move{
			ResourceID: p.id,
			OldRoot:    azureGroupID(sub, group),
			NewRoot:    azureGroupID(p.target.Subscription, p.target.ResourceGroup),
		})
	}

	return nil
}

// refusal maps a mover's CheckMove error to the move answer: a conflict or a
// failed precondition is a validation refusal (409); anything else is a
// backend fault answered with its own status.
func refusal(err error) *moveError {
	if cerrors.IsAlreadyExists(err) || cerrors.IsFailedPrecondition(err) {
		return &moveError{status: http.StatusConflict, code: codeMoveValidation, msg: cerrors.Message(err)}
	}

	return &moveError{cause: err}
}

// writeMoveError answers a rejected move request.
func writeMoveError(w http.ResponseWriter, merr *moveError) {
	if merr.cause != nil {
		azurearm.WriteCErr(w, merr.cause)
		return
	}

	azurearm.WriteError(w, merr.status, merr.code, merr.msg)
}

// Segment counts of the ids a move request carries.
const (
	partsTopLevel = 8 // /subscriptions/{sub}/resourceGroups/{rg}/providers/{ns}/{type}/{name}
	partsPair     = 2 // a child resource adds {type}/{name} pairs
)

// resourceID is the part of a resource id a move checks.
type resourceID struct {
	subscription string
	group        string
	// child is true for a resource nested under another one.
	child bool
}

// parseResourceID parses a resource-group-scoped resource id
// "/subscriptions/{sub}/resourceGroups/{rg}/providers/{ns}/{type}/{name}",
// optionally followed by child {type}/{name} pairs. Keywords match
// case-insensitively, as ARM resolves them.
func parseResourceID(id string) (resourceID, bool) {
	parts := strings.Split(strings.Trim(id, "/"), "/")
	if len(parts) < partsTopLevel || (len(parts)-partsTopLevel)%partsPair != 0 {
		return resourceID{}, false
	}

	if !groupPrefix(parts) || !strings.EqualFold(parts[4], "providers") || hasEmpty(parts) {
		return resourceID{}, false
	}

	return resourceID{subscription: parts[1], group: parts[3], child: len(parts) > partsTopLevel}, true
}

// canonicalResourceID rebuilds a resource id that parseResourceID accepted
// with a leading slash, no trailing slash, and the subscriptions,
// resourceGroups and providers keywords spelled the way ARM emits them. The
// other segments keep the request's spelling.
func canonicalResourceID(id string) string {
	parts := strings.Split(strings.Trim(id, "/"), "/")
	if len(parts) < partsTopLevel {
		return id
	}

	parts[0], parts[2], parts[4] = "subscriptions", "resourceGroups", "providers"

	return "/" + strings.Join(parts, "/")
}

// parseGroupID parses "/subscriptions/{sub}/resourceGroups/{name}".
func parseGroupID(id string) (MoveTarget, bool) {
	parts := strings.Split(strings.Trim(id, "/"), "/")
	if len(parts) != partsGroup || !groupPrefix(parts) || hasEmpty(parts) {
		return MoveTarget{}, false
	}

	return MoveTarget{Subscription: parts[1], ResourceGroup: parts[3]}, true
}

// groupPrefix reports whether parts open with subscriptions/{sub}/resourceGroups/{rg}.
func groupPrefix(parts []string) bool {
	return len(parts) >= partsGroup && strings.EqualFold(parts[0], "subscriptions") &&
		strings.EqualFold(parts[2], "resourceGroups")
}

// hasEmpty reports whether any segment is empty, as in "a//b".
func hasEmpty(parts []string) bool {
	for _, p := range parts {
		if p == "" {
			return true
		}
	}

	return false
}

func invalidMove(msg string) *moveError {
	return &moveError{status: http.StatusBadRequest, code: codeInvalidMove, msg: msg}
}
