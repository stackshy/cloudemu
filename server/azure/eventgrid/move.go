package eventgrid

import (
	"strings"

	"github.com/stackshy/cloudemu/v2/services/scope"
)

// MoveTree moves the event subscriptions scoped on a resource that moved to
// another resource group, or on anything nested under it, along with it
// (resourcegroups.IDRekeyer). Azure moves an event subscription with the
// resource it is scoped on, so it answers at the resource's new id, lists
// there, and is gone from the old id.
//
// Subscriptions scoped on a subscription or resource group never match: only
// a resource moves, never its group. Subscriptions on an Event Grid topic live
// in the eventbus driver, and topics have no mover, so they never match
// either.
func (h *Handler) MoveTree(mv scope.Move) {
	h.mu.Lock()
	defer h.mu.Unlock()

	// Collect first, so a re-keyed record is never visited again.
	var moved []*scopedSubRecord

	for key, rec := range h.scopedSubs {
		to, ok := mv.Apply(rec.scope)
		if !ok || to == rec.scope {
			continue
		}

		delete(h.scopedSubs, key)

		// A copy, not an edit in place: a GET or list reads a record it took
		// from the map after letting go of h.mu.
		cp := *rec
		cp.scope = to
		cp.subscription, cp.resourceGroup = scopeContainers(to)
		moved = append(moved, &cp)
	}

	for _, rec := range moved {
		h.scopedSubs[scopedSubKey(rec.scope, rec.name)] = rec
	}
}

// scopeContainers returns the subscription and resource group an ARM scope
// lies in, either empty when the scope has none.
func scopeContainers(id string) (subscription, resourceGroup string) {
	var sp scopedSubPath

	parseScopeContainers(strings.Split(strings.Trim(id, "/"), "/"), &sp)

	return sp.subscription, sp.resourceGroup
}
