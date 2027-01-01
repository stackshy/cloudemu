package resourcegroups

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	lockdriver "github.com/stackshy/cloudemu/v2/services/managementlocks/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/resourcegroups/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// maxMoveResources is the most resources one move request may list.
const maxMoveResources = 800

// stateMoving is the provisioningState of a group while resources move out of
// it or into it.
const stateMoving = "MovingResources"

// Segment counts of the ids a move request carries.
const (
	partsGroup    = 4 // /subscriptions/{sub}/resourceGroups/{rg}
	partsTopLevel = 8 // the group, then /providers/{ns}/{type}/{name}
	partsPair     = 2 // a child resource adds {type}/{name} pairs
)

// Locks are the management locks a move checks on its target group.
type Locks interface {
	// Covering returns the locks on path and on every scope above it.
	Covering(path string) []lockdriver.Lock
}

// SetLocks sets the management locks a move honors. Nil checks none.
func (m *Mock) SetLocks(l Locks) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.locks = l
}

// SetInventory sets the listing of the ids of all resources. It tells a resource
// whose type cannot move from one that does not exist.
func (m *Mock) SetInventory(ids func(ctx context.Context) ([]string, error)) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.inventory = ids
}

// Move moves the resources ids of the group sub/src into the group with the ARM
// id dst, which may be in another subscription. validateOnly checks the request
// and moves nothing. Both groups refuse writes until the move is over, and a
// second move or a delete of one of them waits for it. As in Azure, a failure
// ends the move: what moved before it stays in the target group.
//
//cloudemu:operation arm
func (m *Mock) Move(ctx context.Context, sub, src, dst string, ids []string, validateOnly bool) error {
	source := scope.Scope{Subscription: sub, ResourceGroup: src}

	if err := m.inSubscription(ctx, sub); err != nil {
		return err
	}

	target, err := m.moveTarget(ctx, source, dst, len(ids))
	if err != nil {
		return err
	}

	release, err := m.holdForMove(source, target, validateOnly)
	if err != nil {
		return err
	}
	defer release()

	if err := checkMoveIDs(source, ids); err != nil {
		return err
	}

	if err := m.checkMoveLocks(target); err != nil {
		return err
	}

	moves := make([]scope.Move, len(ids))
	for i, id := range ids {
		moves[i] = scope.Move{ResourceID: canonicalResourceID(id), OldRoot: groupID(source), NewRoot: groupID(target)}

		if err := m.checkMovable(ctx, moves[i]); err != nil {
			return err
		}
	}

	if validateOnly {
		return nil
	}

	return m.runMoves(opdriver.WithoutSlot(ctx), moves)
}

func (m *Mock) runMoves(ctx context.Context, moves []scope.Move) error {
	members := m.registry()

	for _, mv := range moves {
		err := members.Move(ctx, mv)
		if cerrors.IsNotFound(err) {
			return resourceNotFound(mv.ResourceID)
		}

		if err != nil {
			return err
		}
	}

	return nil
}

// moveTarget returns the group dst names, which must exist and differ from src.
// Moved resources take the group's own spelling of its subscription and name.
func (m *Mock) moveTarget(ctx context.Context, src scope.Scope, dst string, count int) (scope.Scope, error) {
	if !m.Exists(src.Subscription, src.ResourceGroup) {
		return scope.Scope{}, notFound(src.ResourceGroup)
	}

	if count == 0 {
		return scope.Scope{}, invalidMove("The request must list at least one resource to move.")
	}

	if count > maxMoveResources {
		return scope.Scope{}, invalidMove("A single move request cannot list more than %d resources.", maxMoveResources)
	}

	target, ok := parseGroupID(dst)
	if !ok {
		return scope.Scope{}, invalidMove("The target resource group '%s' is not a valid resource group id. "+
			"Expected '/subscriptions/{subscriptionId}/resourceGroups/{name}'.", dst)
	}

	if key(target.Subscription, target.ResourceGroup) == key(src.Subscription, src.ResourceGroup) {
		return scope.Scope{}, invalidMove("The source and target resource groups are the same.")
	}

	if err := m.inSubscription(ctx, target.Subscription); err != nil {
		return scope.Scope{}, err
	}

	body, ok := m.Get(target.Subscription, target.ResourceGroup)
	if !ok {
		return scope.Scope{}, notFound(target.ResourceGroup)
	}

	id, _ := body["id"].(string)
	if own, ok := parseGroupID(id); ok {
		return own, nil
	}

	return target, nil
}

// holdForMove waits for a move that uses one of the groups and marks both as
// moving. The caller calls release once. A validation waits too, so that it does
// not see half a move, but marks nothing.
func (m *Mock) holdForMove(src, dst scope.Scope, validateOnly bool) (release func(), err error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	from, to := key(src.Subscription, src.ResourceGroup), key(dst.Subscription, dst.ResourceGroup)
	for m.moving[from] || m.moving[to] {
		m.moved.Wait()
	}

	for k, name := range map[string]string{from: src.ResourceGroup, to: dst.ResourceGroup} {
		if !m.store.Has(k) {
			return nil, notFound(name)
		}

		if err := m.writable(k, name); err != nil {
			return nil, err
		}
	}

	if validateOnly {
		return func() {}, nil
	}

	m.moving[from], m.moving[to] = true, true

	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()

		delete(m.moving, from)
		delete(m.moving, to)
		m.moved.Broadcast()
	}, nil
}

// checkMoveIDs checks that every id is a top-level resource in the source
// group, listed once. Child resources move with their parent and cannot be
// moved on their own.
func checkMoveIDs(src scope.Scope, ids []string) error {
	seen := make(map[string]bool, len(ids))

	for _, id := range ids {
		in, child, ok := parseResourceID(id)
		if !ok {
			return invalidMove("'%s' is not a valid resource id.", id)
		}

		if key(in.Subscription, in.ResourceGroup) != key(src.Subscription, src.ResourceGroup) {
			return invalidMove("The resource '%s' is not in the source resource group '%s'. The resources being moved "+
				"must all be in the same source resource group.", id, src.ResourceGroup)
		}

		if child {
			return invalidMove("The resource '%s' is a child resource. Only top-level resources can be moved; "+
				"child resources move with their parent.", id)
		}

		k := strings.ToLower(strings.Trim(id, "/"))
		if seen[k] {
			return invalidMove("The resource '%s' is listed more than once.", id)
		}

		seen[k] = true
	}

	return nil
}

// checkMoveLocks refuses a move into a group that a read-only lock covers. A
// lock on a listed resource does not block the move: Azure moves the resource,
// and the lock with it.
func (m *Mock) checkMoveLocks(dst scope.Scope) error {
	m.mu.RLock()
	locks := m.locks
	m.mu.RUnlock()

	if locks == nil {
		return nil
	}

	target := groupID(dst)

	l, blocked := lockdriver.BlockingWrite(locks.Covering(target))
	if !blocked {
		return nil
	}

	return cerrors.NewReasonf(cerrors.FailedPrecondition, driver.ReasonScopeLocked,
		"The scope '%s' cannot perform 'write' operation because the following scope(s) are locked: '%s'. "+
			"Please remove the lock and try again.", target, l.Scope)
}

// checkMovable reports why a resource cannot move.
func (m *Mock) checkMovable(ctx context.Context, mv scope.Move) error {
	err := m.registry().CheckMove(ctx, mv)

	switch {
	case err == nil:
		return nil
	case cerrors.IsAlreadyExists(err) || cerrors.IsFailedPrecondition(err):
		return cerrors.NewReason(cerrors.FailedPrecondition, driver.ReasonMoveValidation, cerrors.Message(err))
	case !cerrors.IsNotFound(err):
		return err
	}

	listed, err := m.inInventory(ctx, mv.ResourceID)
	if err != nil {
		return err
	}

	if !listed {
		return resourceNotFound(mv.ResourceID)
	}

	return cerrors.NewReasonf(cerrors.FailedPrecondition, driver.ReasonMoveNotSupported,
		"The resource '%s' cannot be moved: the emulator does not support moving this resource type.", mv.ResourceID)
}

// inInventory reports whether the inventory lists id. The inventory names every
// resource in the emulator's own subscription, so ids compare from the resource
// group on.
func (m *Mock) inInventory(ctx context.Context, id string) (bool, error) {
	m.mu.RLock()
	list := m.inventory
	m.mu.RUnlock()

	if list == nil {
		return false, nil
	}

	all, err := list(ctx)
	if err != nil {
		return false, err
	}

	want := inGroup(id)

	for _, have := range all {
		if inGroup(have) == want {
			return true, nil
		}
	}

	return false, nil
}

// inGroup returns id from its resource group on, lower-cased, or "" when it
// names none.
func inGroup(id string) string {
	_, rest, _ := strings.Cut(strings.ToLower(id), "/resourcegroups/")

	return rest
}

// parseResourceID returns the group of a resource id and whether the resource is
// nested under another one.
func parseResourceID(id string) (in scope.Scope, child, ok bool) {
	parts := strings.Split(strings.Trim(id, "/"), "/")
	if len(parts) < partsTopLevel || (len(parts)-partsTopLevel)%partsPair != 0 || !strings.EqualFold(parts[partsGroup], "providers") {
		return scope.Scope{}, false, false
	}

	for _, p := range parts {
		if p == "" {
			return scope.Scope{}, false, false
		}
	}

	in, ok = parseGroupID(strings.Join(parts[:partsGroup], "/"))

	return in, len(parts) > partsTopLevel, ok
}

// canonicalResourceID rebuilds an id that parseResourceID accepted with a
// leading slash, no trailing slash, and the keywords spelled the way ARM emits
// them. The other segments keep the request's spelling.
func canonicalResourceID(id string) string {
	parts := strings.Split(strings.Trim(id, "/"), "/")
	parts[0], parts[2], parts[partsGroup] = "subscriptions", "resourceGroups", "providers"

	return "/" + strings.Join(parts, "/")
}

// parseGroupID parses "/subscriptions/{sub}/resourceGroups/{name}".
func parseGroupID(id string) (scope.Scope, bool) {
	parts := strings.Split(strings.Trim(id, "/"), "/")
	if len(parts) != partsGroup || !strings.EqualFold(parts[0], "subscriptions") || !strings.EqualFold(parts[2], "resourceGroups") {
		return scope.Scope{}, false
	}

	return scope.Scope{Subscription: parts[1], ResourceGroup: parts[3]}, parts[1] != "" && parts[3] != ""
}

func groupID(s scope.Scope) string {
	return "/subscriptions/" + s.Subscription + "/resourceGroups/" + s.ResourceGroup
}

func invalidMove(format string, args ...any) error {
	return cerrors.NewReasonf(cerrors.InvalidArgument, driver.ReasonInvalidMove, format, args...)
}

func resourceNotFound(id string) error {
	in, _, _ := parseResourceID(id)

	return cerrors.NewReasonf(cerrors.NotFound, driver.ReasonResourceNotFound,
		"The Resource '%s' under resource group '%s' was not found.", id, in.ResourceGroup)
}
