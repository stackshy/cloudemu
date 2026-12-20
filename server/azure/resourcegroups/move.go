package resourcegroups

import (
	"context"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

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

// moveError is a move request rejected with an ARM error.
type moveError struct {
	status int
	code   string
	msg    string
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
func (h *Handler) serveMove(w http.ResponseWriter, r *http.Request, sub, name string, apply bool) {
	if r.Method != http.MethodPost {
		azurearm.WriteError(w, http.StatusMethodNotAllowed, codeMethodNotAllowed, "POST required")
		return
	}

	if !h.store.Exists(sub, name) {
		azurearm.WriteError(w, http.StatusNotFound, codeGroupNotFound, msgGroupNotFoundPrefix+name+msgGroupNotFoundSuffix)
		return
	}

	var req moveRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	// One move at a time: the check and the re-scope must see the same
	// inventory, the way real ARM locks both groups for the move.
	h.moveMu.Lock()
	defer h.moveMu.Unlock()

	plan, merr := h.planMove(r.Context(), sub, name, &req)
	if merr != nil {
		azurearm.WriteError(w, merr.status, merr.code, merr.msg)
		return
	}

	if apply {
		if err := runMove(r.Context(), plan); err != nil {
			azurearm.WriteCErr(w, err)
			return
		}
	}

	w.Header().Set("Location", absoluteURL(r, "/subscriptions/"+sub+"/operationresults/"+idgen.UUID()))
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
	movers := h.movers
	h.mu.RUnlock()

	plan := make([]plannedMove, 0, len(req.Resources))

	for _, id := range req.Resources {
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
		return MoveTarget{}, invalidMove("A single move request cannot list more than 800 resources.")
	}

	target, ok := parseGroupID(req.TargetResourceGroup)
	if !ok {
		return MoveTarget{}, invalidMove("The target resource group '" + req.TargetResourceGroup +
			"' is not a valid resource group id. Expected '/subscriptions/{subscriptionId}/resourceGroups/{name}'.")
	}

	if strings.EqualFold(target.Subscription, sub) && strings.EqualFold(target.ResourceGroup, group) {
		return MoveTarget{}, invalidMove("The source and target resource groups are the same.")
	}

	if !h.store.Exists(target.Subscription, target.ResourceGroup) {
		return MoveTarget{}, &moveError{
			status: http.StatusNotFound, code: codeGroupNotFound,
			msg: msgGroupNotFoundPrefix + target.ResourceGroup + msgGroupNotFoundSuffix,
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
		rp, ok := azurearm.ParsePath(id)
		if !ok || rp.Provider == "" || rp.ResourceName == "" {
			return invalidMove("'" + id + "' is not a valid resource id.")
		}

		if !strings.EqualFold(rp.Subscription, sub) || !strings.EqualFold(rp.ResourceGroup, group) {
			return invalidMove("The resource '" + id + "' is not in the source resource group '" + group +
				"'. The resources being moved must all be in the same source resource group.")
		}

		if rp.Depth > 1 {
			return invalidMove("The resource '" + id + "' is a child resource. Only top-level resources can be " +
				"moved; child resources move with their parent.")
		}

		key := strings.ToLower(id)
		if seen[key] {
			return invalidMove("The resource '" + id + "' is listed more than once.")
		}

		seen[key] = true
	}

	return nil
}

// ownerOf returns the mover that owns id. A resource no mover owns is either
// unsupported (the inventory still lists it) or missing.
func (h *Handler) ownerOf(
	ctx context.Context, movers []ResourceMover, id string, target MoveTarget, group string,
) (ResourceMover, *moveError) {
	for _, m := range movers {
		owned, err := m.CheckMove(ctx, id, target)
		if err != nil {
			return nil, &moveError{status: http.StatusConflict, code: codeMoveValidation, msg: cerrors.Message(err)}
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
// rest stay in the source group.
func runMove(ctx context.Context, plan []plannedMove) error {
	for _, p := range plan {
		if err := p.mover.MoveResource(ctx, p.id, p.target); err != nil {
			return err
		}
	}

	return nil
}

// parseGroupID parses "/subscriptions/{sub}/resourceGroups/{name}".
func parseGroupID(id string) (MoveTarget, bool) {
	rp, ok := azurearm.ParsePath(id)
	if !ok || rp.ResourceGroup == "" || rp.Provider != "" {
		return MoveTarget{}, false
	}

	parts := strings.Split(strings.Trim(id, "/"), "/")
	if len(parts) != partsGroup {
		return MoveTarget{}, false
	}

	return MoveTarget{Subscription: rp.Subscription, ResourceGroup: rp.ResourceGroup}, true
}

func invalidMove(msg string) *moveError {
	return &moveError{status: http.StatusBadRequest, code: codeInvalidMove, msg: msg}
}
