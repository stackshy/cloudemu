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
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/resourcegroups/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

var (
	_ snapshot.Versioned    = (*Mock)(nil)
	_ driver.ResourceGroups = (*Mock)(nil)
	_ driver.Membership     = (*Mock)(nil)
)

// stateDeleting is the provisioningState of a group whose delete is running.
const stateDeleting = "Deleting"

// Mock stores resource-group bodies, the ARM JSON the handler serves.
type Mock struct {
	mu    sync.RWMutex
	store *memstore.Store[map[string]any]
	// members are the services a group delete cascades into.
	members *containers.Registry
	// subscriptions tells which subscriptions exist. Nil accepts any.
	subscriptions scope.Containers
	// deleting holds the groups whose delete is running, and failures why the
	// last delete of a group failed, until its operation is recorded. Neither
	// outlives the request, so no snapshot holds them.
	deleting map[string]bool
	failures map[string]*opdriver.Error
	// moving holds the groups a move uses, and moved wakes who waits for one.
	moving map[string]bool
	moved  *sync.Cond
	// locks and inventory are what a move reads of other services.
	locks     Locks
	inventory func(ctx context.Context) ([]string, error)

	writes *memstore.Counter // of the whole state, for Generation
}

// New returns an empty resource-group store.
func New(_ *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	m := &Mock{
		writes:   writes,
		store:    memstore.New[map[string]any](counted),
		members:  containers.NewRegistry(containers.Cascade),
		deleting: make(map[string]bool),
		failures: make(map[string]*opdriver.Error),
		moving:   make(map[string]bool),
	}
	m.moved = sync.NewCond(&m.mu)

	return m
}

func key(sub, name string) string {
	return strings.ToLower(sub) + "/" + strings.ToLower(name)
}

// Put stores body as the group sub/name and reports whether a group of that
// name already existed.
//
//cloudemu:nointercept it seeds a group without a request; not a client call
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

	k := key(sub, name)

	body, ok := m.store.Get(k)
	if !ok {
		return nil, false
	}

	return m.view(k, body), true
}

// view returns the body a client sees of the group at k: a group reads
// Deleting while its delete runs and MovingResources during a move. The caller
// holds m.mu.
func (m *Mock) view(k string, stored map[string]any) map[string]any {
	body, state := clone(stored), ""

	switch {
	case m.deleting[k]:
		state = stateDeleting
	case m.moving[k]:
		state = stateMoving
	default:
		return body
	}

	body["properties"] = map[string]any{"provisioningState": state}

	return body
}

// Exists reports whether the group sub/name exists.
//
//cloudemu:nointercept the group gate reads it on every resource request; a resource group fault must not break them
func (m *Mock) Exists(sub, name string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.store.Has(key(sub, name))
}

// RequireResourceGroup refuses a group sub/name that does not exist.
//
//cloudemu:nointercept a resource listing reads it; a resource group fault must not break it
func (m *Mock) RequireResourceGroup(sub, name string) error {
	if m.Exists(sub, name) {
		return nil
	}

	return cerrors.NewReasonf(cerrors.NotFound, "ResourceGroupNotFound", "Resource group '%s' could not be found.", name)
}

// CreateOrUpdateResourceGroup stores body as the group sub/name and reports
// whether it replaced one. The location of a group is fixed when it is
// created: another one is refused, and another spelling keeps the stored one.
func (m *Mock) CreateOrUpdateResourceGroup(ctx context.Context, sub, name string, body map[string]any) (existed bool, err error) {
	if err := m.inSubscription(ctx, sub); err != nil {
		return false, err
	}

	location, err := checkGroup(name, body)
	if err != nil {
		return false, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	k := key(sub, name)
	if err := m.writable(k, name); err != nil {
		return false, err
	}

	stored, existed := m.store.Get(k)
	body = clone(body)
	body["location"] = location

	if existed {
		was, _ := stored["location"].(string)

		if !sameLocation(was, location) {
			return true, cerrors.NewReasonf(cerrors.AlreadyExists, driver.ReasonInvalidLocation,
				"Invalid resource group location '%s'. The Resource group already exists in location '%s'.", location, was)
		}

		body["location"] = was
	}

	m.store.Set(k, body)

	return existed, nil
}

// sameLocation compares two spellings of a location, such as "West US" and
// "westus".
func sameLocation(a, b string) bool {
	norm := func(l string) string { return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(l), " ", "")) }

	return norm(a) == norm(b)
}

// UpdateResourceGroup sets the top-level members of the group sub/name that
// changes holds and returns a copy of the result.
func (m *Mock) UpdateResourceGroup(ctx context.Context, sub, name string, changes map[string]any) (map[string]any, error) {
	if err := m.inSubscription(ctx, sub); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	k := key(sub, name)

	stored, ok := m.store.Get(k)
	if !ok {
		return nil, notFound(name)
	}

	if err := m.writable(k, name); err != nil {
		return nil, err
	}

	body := clone(stored)
	maps.Copy(body, clone(changes))
	m.store.Set(k, body)

	return clone(body), nil
}

// GetResourceGroup returns a copy of the group sub/name.
func (m *Mock) GetResourceGroup(ctx context.Context, sub, name string) (map[string]any, error) {
	if err := m.inSubscription(ctx, sub); err != nil {
		return nil, err
	}

	body, ok := m.Get(sub, name)
	if !ok {
		return nil, notFound(name)
	}

	return body, nil
}

// CheckResourceGroupExistence reports whether the group sub/name exists.
func (m *Mock) CheckResourceGroupExistence(ctx context.Context, sub, name string) (bool, error) {
	if err := m.inSubscription(ctx, sub); err != nil {
		return false, err
	}

	return m.Exists(sub, name), nil
}

// ListResourceGroups returns copies of every group in sub, ordered by lowercased
// name.
func (m *Mock) ListResourceGroups(ctx context.Context, sub string) ([]map[string]any, error) {
	if err := m.inSubscription(ctx, sub); err != nil {
		return nil, err
	}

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
		out = append(out, m.view(k, matched[k]))
	}

	return out
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures every resource group keyed by lowercased subscription and
// name. IncludeBodies is unused: groups hold no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return snapshot.Value(m.store.Freeze()), nil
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
