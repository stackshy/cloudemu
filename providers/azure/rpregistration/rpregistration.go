// Package rpregistration holds the resource providers Azure publishes with
// their types and api-versions, the registration state of each subscription
// (Providers - Register / Unregister) and the rule ARM applies to it: a write into a namespace the subscription has unregistered
// fails until the namespace is registered again. The store is part of
// snapshots so serve --persist keeps the state across a restart.
package rpregistration

import (
	"context"
	"sort"
	"strings"
	"sync"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/rpregistration/driver"
)

var (
	_ driver.Registrations = (*Mock)(nil)
	_ driver.Admission     = (*Mock)(nil)
	_ driver.Catalog       = (*Mock)(nil)
)

// Mock is the registration store keyed by subscription and lower-cased
// namespace.
type Mock struct {
	mu    sync.Mutex
	store *memstore.Store[driver.Registration]

	writes *memstore.Counter // of the whole state, for Generation

	// logNewer logs the first api-version of a type that is newer than the
	// catalog.
	logNewer func(typ, version, newest string)
}

// New returns an empty store.
func New() *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{writes: writes, store: memstore.New[driver.Registration](counted), logNewer: newVersionLog()}
}

func key(sub, ns string) string {
	return strings.ToLower(sub) + "\x00" + strings.ToLower(ns)
}

// GetRegistration returns the state of a namespace, or NotFound when the
// subscription has never changed it.
func (m *Mock) GetRegistration(_ context.Context, sub, ns string) (*driver.Registration, error) {
	r, ok := m.store.Get(key(sub, ns))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "The resource provider '%s' has no registration.", ns)
	}

	return &r, nil
}

// ListRegistrations returns the namespaces whose state the subscription has
// changed, ordered by namespace.
func (m *Mock) ListRegistrations(_ context.Context, sub string) ([]driver.Registration, error) {
	prefix := key(sub, "")

	var out []driver.Registration

	for k, r := range m.store.All() {
		if strings.HasPrefix(k, prefix) {
			out = append(out, r)
		}
	}

	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Namespace) < strings.ToLower(out[j].Namespace) })

	return out, nil
}

// RegisterProvider marks a namespace Registered.
func (m *Mock) RegisterProvider(_ context.Context, sub, ns string) (*driver.Registration, error) {
	return m.set(sub, ns, driver.StateRegistered), nil
}

// RegisterForDeployment marks a namespace a template deployment uses Registered.
//
//cloudemu:nointercept part of a deployment, not a registration call
func (m *Mock) RegisterForDeployment(sub, ns string) {
	m.set(sub, ns, driver.StateRegistered)
}

// UnregisterProvider marks a namespace Unregistered. Writes into it then fail
// with FailedPrecondition until it is registered again. inUse reports whether
// the subscription still has resources of the namespace; ARM refuses to
// unregister it then.
func (m *Mock) UnregisterProvider(_ context.Context, sub, ns string, inUse bool) (*driver.Registration, error) {
	if inUse {
		return nil, cerrors.Newf(cerrors.FailedPrecondition,
			"The resource provider '%s' cannot be unregistered because the subscription still has resource types from it.", ns)
	}

	return m.set(sub, ns, driver.StateUnregistered), nil
}

// set stores a state the caller chose.
func (m *Mock) set(sub, ns, state string) *driver.Registration {
	m.mu.Lock()
	defer m.mu.Unlock()

	r := driver.Registration{Subscription: sub, Namespace: ns, State: state, Explicit: true}
	m.store.Set(key(sub, ns), r)

	return &r
}

// AdmitWrite decides whether a create, update or action may run in a
// namespace. A namespace the subscription unregistered refuses it with
// FailedPrecondition. A namespace that starts NotRegistered and was never
// touched is registered on first use, the way az, Terraform and the portal
// register a provider before they create into it, so clients that never call
// register keep working.
//
//cloudemu:nointercept the registration gate runs it on every write; a registration fault must not break other operations
func (m *Mock) AdmitWrite(sub, ns, initial string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	r, ok := m.store.Get(key(sub, ns))

	switch {
	case ok && r.Explicit && r.State != driver.StateRegistered:
		return cerrors.Newf(cerrors.FailedPrecondition,
			"The subscription is not registered to use namespace '%s'. See https://aka.ms/rps-not-found for how to register subscriptions.",
			r.Namespace)
	case !ok && initial != driver.StateRegistered:
		m.store.Set(key(sub, ns), driver.Registration{Subscription: sub, Namespace: ns, State: driver.StateRegistered})
	}

	return nil
}
