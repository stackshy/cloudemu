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
	_ snapshot.Snapshottable = (*Mock)(nil)
	_ driver.Subscriptions   = (*Mock)(nil)
	_ driver.Directory       = (*Mock)(nil)
)

// Mock stores the subscriptions by lowercased id.
type Mock struct {
	mu         sync.RWMutex
	store      *memstore.Store[driver.Subscription]
	configured []string // lowercased, in the order of the configuration
}

// New returns a store with the subscriptions of o: AccountID, then
// AzureSubscriptions.
func New(o *config.Options) *Mock {
	m := &Mock{store: memstore.New[driver.Subscription]()}

	for _, id := range append([]string{o.AccountID}, o.AzureSubscriptions...) {
		if k := key(id); !m.store.Has(k) {
			m.store.Set(k, enabled(id))
			m.configured = append(m.configured, k)
		}
	}

	return m
}

func key(id string) string { return strings.ToLower(id) }

func enabled(id string) driver.Subscription {
	return driver.Subscription{ID: id, DisplayName: displayName, State: driver.StateEnabled, TenantID: TenantID}
}

// CreateSubscription adds an enabled subscription.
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

// GetSubscription returns the subscription id.
func (m *Mock) GetSubscription(_ context.Context, id string) (*driver.Subscription, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	s, ok := m.store.Get(key(id))
	if !ok {
		return nil, driver.NotFound(id)
	}

	return &s, nil
}

// ListSubscriptions lists the configured subscriptions in their order, so a CLI
// that takes the first as its default takes the provider's own, then the others
// by id.
func (m *Mock) ListSubscriptions(_ context.Context) ([]driver.Subscription, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	rank := func(s driver.Subscription) int {
		if i := slices.Index(m.configured, key(s.ID)); i >= 0 {
			return i
		}

		return len(m.configured)
	}

	out := make([]driver.Subscription, 0, m.store.Len())
	for _, s := range m.store.All() {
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

	keep := make([]driver.Subscription, 0, len(m.configured))

	for _, k := range m.configured {
		if s, ok := m.store.Get(k); ok {
			keep = append(keep, s)
		}
	}

	if err := m.store.LoadSnapshot(seg.State); err != nil {
		return fmt.Errorf("subscriptions: restore store: %w", err)
	}

	for _, s := range keep {
		m.store.Set(key(s.ID), s)
	}

	return nil
}
