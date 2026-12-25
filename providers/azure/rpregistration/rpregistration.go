// Package rpregistration holds the resource-provider registration state of
// each subscription (Providers - Register / Unregister) and the rule ARM
// applies to it: a write into a namespace the subscription has unregistered
// fails until the namespace is registered again. The store is part of
// snapshots so serve --persist keeps the state across a restart.
package rpregistration

import (
	"strings"
	"sync"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
)

// Registration states ARM reports: NotRegistered for a namespace never
// registered, Unregistered once a registration has been removed.
const (
	StateRegistered    = "Registered"
	StateNotRegistered = "NotRegistered"
	StateUnregistered  = "Unregistered"
)

// Registration is the stored state of one namespace in one subscription.
// Explicit marks a state a caller set with register or unregister, as opposed
// to a namespace registered on first use.
type Registration struct {
	Subscription string `json:"subscription"`
	Namespace    string `json:"namespace"`
	State        string `json:"state"`
	Explicit     bool   `json:"explicit,omitempty"`
}

// Mock is the registration store keyed by subscription and lower-cased
// namespace.
//
//cloudemu:nointercept H1-def-driverless-providers: no driver interface
type Mock struct {
	mu    sync.Mutex
	store *memstore.Store[Registration]
}

// New returns an empty store.
func New() *Mock {
	return &Mock{store: memstore.New[Registration]()}
}

func key(sub, ns string) string {
	return strings.ToLower(sub) + "\x00" + strings.ToLower(ns)
}

// State returns the registration state of a namespace, or initial when the
// subscription has never changed it.
func (m *Mock) State(sub, ns, initial string) string {
	if r, ok := m.store.Get(key(sub, ns)); ok {
		return r.State
	}

	return initial
}

// Register marks a namespace Registered.
func (m *Mock) Register(sub, ns string) {
	m.set(sub, ns, StateRegistered, true)
}

// Unregister marks a namespace Unregistered. Writes into it then fail with
// FailedPrecondition until it is registered again. inUse reports whether the
// subscription still has resources of the namespace; ARM refuses to
// unregister it then.
func (m *Mock) Unregister(sub, ns string, inUse bool) error {
	if inUse {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"The resource provider '%s' cannot be unregistered because the subscription still has resource types from it.", ns)
	}

	m.set(sub, ns, StateUnregistered, true)

	return nil
}

func (m *Mock) set(sub, ns, state string, explicit bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.store.Set(key(sub, ns), Registration{Subscription: sub, Namespace: ns, State: state, Explicit: explicit})
}

// AdmitWrite decides whether a create, update or action may run in a
// namespace. A namespace the subscription unregistered refuses it with
// FailedPrecondition. A namespace that starts NotRegistered and was never
// touched is registered on first use, the way az, Terraform and the portal
// register a provider before they create into it, so clients that never call
// register keep working.
func (m *Mock) AdmitWrite(sub, ns, initial string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	r, ok := m.store.Get(key(sub, ns))

	switch {
	case ok && r.Explicit && r.State != StateRegistered:
		return cerrors.Newf(cerrors.FailedPrecondition,
			"The subscription is not registered to use namespace '%s'. See https://aka.ms/rps-not-found for how to register subscriptions.",
			r.Namespace)
	case !ok && initial != StateRegistered:
		m.store.Set(key(sub, ns), Registration{Subscription: sub, Namespace: ns, State: StateRegistered})
	}

	return nil
}
