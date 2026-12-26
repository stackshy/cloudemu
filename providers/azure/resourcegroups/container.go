package resourcegroups

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/resourcegroups/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

var _ scope.Containers = (*Mock)(nil)

// SetMembers names the services whose resources go with their resource group.
func (m *Mock) SetMembers(r *containers.Registry) {
	r.Register(m)

	m.mu.Lock()
	defer m.mu.Unlock()

	m.members = r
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
	default:
		return scope.StateActive, true
	}
}

// writable refuses a write to a group whose delete is running. The caller
// holds m.mu.
func (m *Mock) writable(k, name string) error {
	if !m.deleting[k] {
		return nil
	}

	return driver.BeingDeleted(name)
}
