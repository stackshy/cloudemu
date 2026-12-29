// Package managementlocks holds Azure management locks (Microsoft.Authorization/locks) in
// a persisted store, so serve --persist keeps them, and the delete protection
// they give, across a restart. The ARM wire handler and the enforcement gate in
// server/azure/locks translate the requests and decide which ones a lock blocks.
package managementlocks

import (
	"context"
	"sort"
	"strings"
	"sync"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/managementlocks/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

var _ driver.Locks = (*Mock)(nil)
var _ driver.Enforcement = (*Mock)(nil)

// Mock is the management-lock store, keyed case-insensitively by (scope,
// lockName) so a lock created via one SDK scope variant is found by another that
// differs only in path casing (e.g. resourceGroups vs resourcegroups).
type Mock struct {
	containers.Reporter

	mu    sync.Mutex // makes a create-or-replace report atomic
	store *memstore.Store[driver.Lock]

	writes *memstore.Counter // of the whole state, for Generation
}

// New returns an empty lock store.
func New() *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{writes: writes, store: memstore.New[driver.Lock](counted)}
}

// key builds the case-insensitive key for a (scope, name) pair. The NUL
// separator cannot appear in an ARM path, so distinct pairs never collide.
func key(scope, name string) string {
	return strings.ToLower(scope) + "\x00" + strings.ToLower(name)
}

// CreateOrUpdateLock stores a lock and reports whether it is new. The level must
// be CanNotDelete or ReadOnly in any case and is stored in the enum's casing,
// and the name and notes must be valid; an invalid lock is InvalidArgument and
// stores nothing.
func (m *Mock) CreateOrUpdateLock(_ context.Context, lock driver.Lock) (stored *driver.Lock, created bool, err error) {
	if lock.Level, err = CanonicalLevel(lock.Level); err != nil {
		return nil, false, err
	}

	if err := ValidateLock(lock.Name, lock.Notes); err != nil {
		return nil, false, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	k := key(lock.Scope, lock.Name)
	created = !m.store.Has(k)
	m.store.Set(k, lock)

	return &lock, created, nil
}

// GetLock returns the lock at (scope, name).
func (m *Mock) GetLock(_ context.Context, lockScope, name string) (*driver.Lock, error) {
	l, ok := m.store.Get(key(lockScope, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "management lock not found: %s", name)
	}

	return &l, nil
}

// DeleteLock removes the lock at (scope, name), reporting whether it existed.
func (m *Mock) DeleteLock(ctx context.Context, lockScope, name string) (_ bool, err error) {
	defer m.Extensions().DeletedID(ctx, &err, lockScope+"/providers/Microsoft.Authorization/locks/"+name)

	return m.store.Delete(key(lockScope, name)), nil
}

// ListLocks lists the locks at scope and, mirroring real Azure's inheritance, at
// any child scope beneath it, ordered by (scope, name).
func (m *Mock) ListLocks(_ context.Context, lockScope string) ([]driver.Lock, error) {
	return m.Under(lockScope), nil
}

// ListLocksAtScope returns the locks that apply at scope, the ones on it and on
// every scope above it (the $filter=atScope() listing), ordered by (scope, name).
func (m *Mock) ListLocksAtScope(_ context.Context, lockScope string) ([]driver.Lock, error) {
	out := m.Covering(lockScope)
	sortLocks(out)

	return out, nil
}

// Covering returns every lock at path or at any ancestor scope above it: the
// upward complement of Under. A stored lock at scope L covers path P iff P == L
// or P starts with L+"/" (a segment-boundary prefix), which yields
// subscription, resource-group and resource inheritance without enumerating
// ancestors. The trailing-slash boundary keeps /subscriptions/S1 from matching
// /subscriptions/S10. Comparison is case-insensitive.
//
//cloudemu:nointercept the lock gate reads it on every write; a fault on locks must not break other operations
func (m *Mock) Covering(path string) []driver.Lock {
	want := strings.ToLower(path)

	var out []driver.Lock

	for _, l := range m.store.All() {
		got := strings.ToLower(l.Scope)
		if want == got || strings.HasPrefix(want, got+"/") {
			out = append(out, l)
		}
	}

	return out
}

// Under returns every lock at path or at any scope beneath it, ordered by
// (scope, name).
//
//cloudemu:nointercept the lock gate reads it on every delete; a fault on locks must not break other operations
func (m *Mock) Under(path string) []driver.Lock {
	want := strings.ToLower(path)

	var out []driver.Lock

	for _, l := range m.store.All() {
		got := strings.ToLower(l.Scope)
		if got == want || strings.HasPrefix(got, want+"/") {
			out = append(out, l)
		}
	}

	sortLocks(out)

	return out
}

func sortLocks(locks []driver.Lock) {
	sort.Slice(locks, func(i, j int) bool {
		if locks[i].Scope != locks[j].Scope {
			return locks[i].Scope < locks[j].Scope
		}

		return locks[i].Name < locks[j].Name
	})
}

// PurgeTree deletes every lock on a deleted resource and on what is under it.
//
//cloudemu:nointercept part of the delete of a resource, not a lock operation
func (m *Mock) PurgeTree(_ context.Context, armID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for k, l := range m.store.All() {
		if scope.IDAtOrBelow(l.Scope, armID) {
			m.store.Delete(k)
		}
	}

	return nil
}

// MoveTree moves every lock on a resource that moved to another resource
// group, or on a scope nested under it, into the new group: a lock on a
// resource is an extension of it and moves with it. Only the group root of
// each scope changes (see scope.Move.Apply).
//
//cloudemu:nointercept part of a resource move, not a lock operation
func (m *Mock) MoveTree(mv scope.Move) {
	m.mu.Lock()
	defer m.mu.Unlock()

	for k, l := range m.store.All() {
		moved, ok := mv.Apply(l.Scope)
		if !ok || moved == l.Scope {
			continue
		}

		m.store.Delete(k)

		l.Scope = moved
		m.store.Set(key(l.Scope, l.Name), l)
	}
}
