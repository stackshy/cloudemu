package resourcegroups

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/resourcegroups/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	subdriver "github.com/stackshy/cloudemu/v2/services/subscriptions/driver"
)

var _ scope.Containers = (*Mock)(nil)

// SetMembers names the services whose resources go with their resource group.
func (m *Mock) SetMembers(r *containers.Registry) {
	r.Register(m)

	m.mu.Lock()
	defer m.mu.Unlock()

	m.members = r
}

// SetSubscriptions names the store of the subscriptions that exist. A group
// operation in any other is refused.
func (m *Mock) SetSubscriptions(s scope.Containers) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.subscriptions = s
}

// inSubscription refuses an operation in a subscription that does not exist.
// The caller does not hold m.mu: it calls another service.
func (m *Mock) inSubscription(ctx context.Context, sub string) error {
	m.mu.RLock()
	subs := m.subscriptions
	m.mu.RUnlock()

	if subs == nil {
		return nil
	}

	if _, ok := subs.State(ctx, scope.Scope{Subscription: sub}); !ok {
		return subdriver.NotFound(sub)
	}

	return nil
}

// State reports the state of the resource group s names.
//
//cloudemu:nointercept the group gate reads it on every resource request; a resource group fault must not break them
func (m *Mock) State(_ context.Context, s scope.Scope) (scope.State, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	k := key(s.Subscription, s.ResourceGroup)

	switch {
	case !m.store.Has(k):
		return scope.StateDeleted, false
	case m.deleting[k]:
		return scope.StateDeleting, true
	case m.moving[k]:
		return scope.StateMoving, true
	default:
		return scope.StateActive, true
	}
}

// writable refuses a write to a group whose delete is running or that a move
// uses. The caller holds m.mu.
func (m *Mock) writable(k, name string) error {
	switch {
	case m.deleting[k]:
		return driver.BeingDeleted(name)
	case m.moving[k]:
		return driver.BeingMoved(name)
	default:
		return nil
	}
}

func (m *Mock) registry() *containers.Registry {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.members
}
