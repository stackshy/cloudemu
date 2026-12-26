// Package resourcegroups provides the in-memory store behind the Azure
// Resource Manager resource-group API (Microsoft.Resources/resourceGroups).
//
// Every ARM resource lives in a resource group, so the store sits on the
// provider next to the services whose resources it gates. That keeps resource
// groups in snapshots, so a persisted server comes back with its groups as well
// as the resources inside them.
//
// A group is keyed by its lowercased subscription and name, because ARM
// resolves both case-insensitively. The stored body keeps the original casing.
package resourcegroups

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"sort"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/resourcegroups/driver"
)

var (
	_ snapshot.Snapshottable = (*Mock)(nil)
	_ driver.ResourceGroups  = (*Mock)(nil)
	_ driver.Membership      = (*Mock)(nil)
)

// Mock stores resource-group bodies, the ARM JSON the handler serves.
type Mock struct {
	mu    sync.RWMutex
	store *memstore.Store[map[string]any]
}

// New returns an empty resource-group store.
func New(_ *config.Options) *Mock {
	return &Mock{store: memstore.New[map[string]any]()}
}

func key(sub, name string) string {
	return strings.ToLower(sub) + "/" + strings.ToLower(name)
}

// Put stores body as the group sub/name and reports whether a group of that
// name already existed.
//
//cloudemu:nointercept the server puts a group back with it when a delete cannot finish; not a client call
func (m *Mock) Put(sub, name string, body map[string]any) (existed bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	k := key(sub, name)
	existed = m.store.Has(k)
	m.store.Set(k, clone(body))

	return existed
}

// Get returns a copy of the group sub/name.
//
//cloudemu:nointercept the checks of other operations read it; a resource group fault must not break them
func (m *Mock) Get(sub, name string) (map[string]any, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	body, ok := m.store.Get(key(sub, name))
	if !ok {
		return nil, false
	}

	return clone(body), true
}

// Exists reports whether the group sub/name exists.
//
//cloudemu:nointercept the group gate reads it on every resource request; a resource group fault must not break them
func (m *Mock) Exists(sub, name string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.store.Has(key(sub, name))
}

// CreateOrUpdateResourceGroup stores body as the group sub/name and reports
// whether it replaced one.
func (m *Mock) CreateOrUpdateResourceGroup(_ context.Context, sub, name string, body map[string]any) (existed bool, err error) {
	return m.Put(sub, name, body), nil
}

// UpdateResourceGroup sets the top-level members of the group sub/name that
// changes holds and returns a copy of the result.
func (m *Mock) UpdateResourceGroup(_ context.Context, sub, name string, changes map[string]any) (map[string]any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	stored, ok := m.store.Get(key(sub, name))
	if !ok {
		return nil, notFound(name)
	}

	body := clone(stored)
	maps.Copy(body, clone(changes))
	m.store.Set(key(sub, name), body)

	return clone(body), nil
}

// GetResourceGroup returns a copy of the group sub/name.
func (m *Mock) GetResourceGroup(_ context.Context, sub, name string) (map[string]any, error) {
	body, ok := m.Get(sub, name)
	if !ok {
		return nil, notFound(name)
	}

	return body, nil
}

// CheckResourceGroupExistence reports whether the group sub/name exists.
func (m *Mock) CheckResourceGroupExistence(_ context.Context, sub, name string) (bool, error) {
	return m.Exists(sub, name), nil
}

// DeleteResourceGroup removes the group sub/name and reports whether it existed.
func (m *Mock) DeleteResourceGroup(_ context.Context, sub, name string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.store.Delete(key(sub, name)), nil
}

// ListResourceGroups returns copies of every group in sub, ordered by lowercased
// name.
func (m *Mock) ListResourceGroups(_ context.Context, sub string) ([]map[string]any, error) {
	return m.List(sub), nil
}

func notFound(name string) error {
	return cerrors.Newf(cerrors.NotFound, "Resource group '%s' could not be found.", name)
}

// List returns copies of every group in sub, ordered by lowercased name.
//
//cloudemu:nointercept the tag name listing reads it; a resource group fault must not break it
func (m *Mock) List(sub string) []map[string]any {
	m.mu.RLock()
	defer m.mu.RUnlock()

	prefix := strings.ToLower(sub) + "/"
	matched := m.store.Filter(func(k string, _ map[string]any) bool { return strings.HasPrefix(k, prefix) })

	keys := make([]string, 0, len(matched))
	for k := range matched {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	out := make([]map[string]any, 0, len(keys))
	for _, k := range keys {
		out = append(out, clone(matched[k]))
	}

	return out
}

// Snapshot captures every resource group keyed by lowercased subscription and
// name. IncludeBodies is unused: groups hold no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	data, err := m.store.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("resourcegroups: snapshot store: %w", err)
	}

	return snapshot.Encoded(json.RawMessage(data))
}

// Restore rebuilds every resource group under its original key.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if len(seg.State) == 0 {
		return nil
	}

	if err := m.store.LoadSnapshot(seg.State); err != nil {
		return fmt.Errorf("resourcegroups: restore store: %w", err)
	}

	return nil
}

// clone deep-copies a JSON-shaped body so callers never share the stored map.
func clone(body map[string]any) map[string]any {
	data, err := json.Marshal(body)
	if err != nil {
		return body
	}

	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		return body
	}

	return out
}
