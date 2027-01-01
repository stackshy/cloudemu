// Package armoverlay stores the ARM request properties the Azure server echoes
// back for a resource although no handler models them, keyed by resource id.
//
// The store sits on the provider so it is part of snapshots: a persisted server
// comes back still echoing the properties a client set, so an IaC re-plan after
// a restart sees no drift.
package armoverlay

import (
	"context"
	"encoding/json"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

var _ scope.ExtensionMember = (*Mock)(nil)

// Mock maps a resource id to its unmodeled properties.
//
//cloudemu:nointercept the ARM codec keeps unmodeled request properties in it; no ARM operation
type Mock struct {
	mu    sync.RWMutex
	store *memstore.Store[map[string]any]

	writes *memstore.Counter // of the whole state, for Generation
}

// New returns an empty overlay store.
func New(_ *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{writes: writes, store: memstore.New[map[string]any](counted)}
}

// Capture records props for id, replacing any previous entry. An empty set
// clears the entry.
func (m *Mock) Capture(id string, props map[string]any) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if len(props) == 0 {
		m.store.Delete(id)
		return
	}

	m.store.Set(id, clone(props))
}

// Lookup returns a copy of the properties recorded for id, or nil.
func (m *Mock) Lookup(id string) map[string]any {
	m.mu.RLock()
	defer m.mu.RUnlock()

	props, ok := m.store.Get(id)
	if !ok {
		return nil
	}

	return clone(props)
}

// PurgeTree drops the entry for id and every entry nested under it, compared
// case-insensitively and bounded by a slash, so purging rg1 never touches
// rg10.
//
//cloudemu:nointercept part of the delete of a resource
func (m *Mock) PurgeTree(_ context.Context, id string) error {
	target := strings.ToLower(strings.TrimRight(id, "/"))
	if target == "" {
		return nil
	}

	prefix := target + "/"

	m.mu.Lock()
	defer m.mu.Unlock()

	for _, key := range m.store.Keys() {
		lk := strings.ToLower(key)
		if lk == target || strings.HasPrefix(lk, prefix) {
			m.store.Delete(key)
		}
	}

	return nil
}

// clone deep-copies a JSON-shaped property set so callers never share the
// stored map.
func clone(props map[string]any) map[string]any {
	data, err := json.Marshal(props)
	if err != nil {
		return props
	}

	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		return props
	}

	return out
}

// MoveTree re-keys the entry of a resource that moved to another resource
// group, and every entry nested under it, into the new group. Only the group
// root of each key changes (see scope.Move.Apply): the server looks an entry up
// with the group name in lower case.
//
//cloudemu:nointercept part of a resource move
func (m *Mock) MoveTree(_ context.Context, mv scope.Move) error {
	i := strings.LastIndexByte(mv.NewRoot, '/') + 1
	mv.NewRoot = mv.NewRoot[:i] + strings.ToLower(mv.NewRoot[i:])

	m.mu.Lock()
	defer m.mu.Unlock()

	for _, key := range m.store.Keys() {
		moved, ok := mv.Apply(key)
		if !ok || moved == key {
			continue
		}

		props, _ := m.store.Get(key)
		m.store.Delete(key)
		m.store.Set(moved, props)
	}

	return nil
}
