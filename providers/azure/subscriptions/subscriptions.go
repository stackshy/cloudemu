// Package subscriptions holds the Azure subscriptions that exist. The ones of
// the configuration always do; a seed adds others. Everything ARM serves lives
// in one of them, so a request in any other is refused.
package subscriptions

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/subscriptions/driver"
)

const (
	// TenantID is the tenant every subscription is in.
	TenantID = "11111111-1111-1111-1111-111111111111"

	displayName   = "CloudEmu Subscription"
	tenantName    = "CloudEmu Directory"
	tenantDomain  = "cloudemu.onmicrosoft.com"
	tenantCountry = "US"
)

var (
	_ snapshot.Versioned   = (*Mock)(nil)
	_ driver.Subscriptions = (*Mock)(nil)
	_ driver.Directory     = (*Mock)(nil)
)

// Mock stores the subscriptions by lowercased id.
type Mock struct {
	mu    sync.RWMutex
	store *memstore.Store[driver.Subscription]
	opts  *config.Options

	// tagsAtScope reads the tag set at an ARM scope, for the tags of a
	// subscription. Nil when nothing wired it.
	tagsAtScope func(scope string) map[string]string

	writes *memstore.Counter // of the whole state, for Generation
}

// New returns a store with the subscriptions of o: AccountID, then
// AzureSubscriptions.
func New(o *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	m := &Mock{writes: writes, store: memstore.New[driver.Subscription](counted), opts: o}
	m.addConfigured()

	return m
}

// configured returns the ids of the configuration, the provider's own first.
func (m *Mock) configured() []string {
	return append([]string{m.opts.AccountID}, m.opts.AzureSubscriptions...)
}

func (m *Mock) addConfigured() {
	for _, id := range m.configured() {
		m.store.SetIfAbsent(key(id), enabled(id))
	}
}

func key(id string) string { return strings.ToLower(id) }

func enabled(id string) driver.Subscription {
	return driver.Subscription{ID: id, DisplayName: displayName, State: driver.StateEnabled, TenantID: TenantID}
}

// CreateSubscription adds an enabled subscription.
//
//cloudemu:nointercept only a seed creates one, and seeding is never recorded, injected or throttled
func (m *Mock) CreateSubscription(_ context.Context, id string) (*driver.Subscription, error) {
	if id == "" || strings.Contains(id, "/") {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "The provided subscription identifier '%s' is malformed or invalid.", id)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.store.Has(key(id)) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "The subscription '%s' already exists.", id)
	}

	s := enabled(id)
	m.store.Set(key(id), s)

	return &s, nil
}

// SetTagsAtScope wires the tag-set store the subscription tags are read
// from: the set at subscriptions/{id}, where a tags/default PUT puts them.
func (m *Mock) SetTagsAtScope(get func(scope string) map[string]string) {
	m.tagsAtScope = get
}

// withTags fills s.Tags from the tag set at the subscription's scope.
func (m *Mock) withTags(s *driver.Subscription) {
	if m.tagsAtScope == nil {
		return
	}

	if tags := m.tagsAtScope("subscriptions/" + s.ID); len(tags) > 0 {
		s.Tags = tags
	}
}

// Exists reports whether the cloud has subscription id. It takes only the lock
// of the store, so other services may ask it while they hold theirs.
func (m *Mock) Exists(id string) bool { return m.store.Has(key(id)) }

// GetSubscription returns the subscription id, with its tags.
func (m *Mock) GetSubscription(_ context.Context, id string) (*driver.Subscription, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	s, ok := m.store.Get(key(id))
	if !ok {
		return nil, driver.NotFound(id)
	}

	m.withTags(&s)

	return &s, nil
}

// ListSubscriptions lists the configured subscriptions in their order, so a CLI
// that takes the first as its default takes the provider's own, then the others
// by id.
func (m *Mock) ListSubscriptions(_ context.Context) ([]driver.Subscription, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	configured := m.configured()
	rank := func(s driver.Subscription) int {
		i := slices.IndexFunc(configured, func(id string) bool { return key(id) == key(s.ID) })
		if i < 0 {
			return len(configured)
		}

		return i
	}

	out := make([]driver.Subscription, 0, m.store.Len())
	for _, s := range m.store.All() {
		m.withTags(&s)
		out = append(out, s)
	}

	slices.SortFunc(out, func(a, b driver.Subscription) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(key(a.ID), key(b.ID)))
	})

	return out, nil
}

// ListTenants returns the one tenant every subscription is in.
func (*Mock) ListTenants(_ context.Context) ([]driver.Tenant, error) {
	return []driver.Tenant{{
		ID:            TenantID,
		DisplayName:   tenantName,
		Category:      "Home",
		CountryCode:   tenantCountry,
		DefaultDomain: tenantDomain,
		Domains:       []string{tenantDomain},
		Type:          "AAD",
	}}, nil
}

// State reports whether the subscription s names exists.
//
//cloudemu:nointercept the subscription gate reads it on every ARM request; a subscription fault must not break them
func (m *Mock) State(_ context.Context, s scope.Scope) (scope.State, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if !m.store.Has(key(s.Subscription)) {
		return scope.StateDeleted, false
	}

	return scope.StateActive, true
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures every subscription. IncludeBodies is unused.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	data, err := m.store.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("subscriptions: snapshot store: %w", err)
	}

	return snapshot.Encoded(json.RawMessage(data))
}

// Restore brings back the subscriptions of a snapshot. The configured ones
// exist whatever the snapshot holds.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	if len(seg.State) == 0 {
		return nil
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	m.store.Clear()

	if err := m.store.LoadSnapshot(seg.State); err != nil {
		return fmt.Errorf("subscriptions: restore store: %w", err)
	}

	m.addConfigured()

	return nil
}
