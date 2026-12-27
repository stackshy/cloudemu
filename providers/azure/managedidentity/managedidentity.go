// Package managedidentity provides an in-memory mock of Azure User-Assigned
// Managed Identities (Microsoft.ManagedIdentity/userAssignedIdentities).
//
// A user-assigned identity is a standalone Azure resource that carries three
// stable, service-minted identifiers: clientId, principalId and tenantId. The
// principalId in particular is captured by callers to grant the identity RBAC
// role assignments, so it MUST stay stable for the lifetime of the identity: it
// is minted once at create time, persisted, and never regenerated on a read.
package managedidentity

import (
	"context"
	"maps"
	"sort"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/managedidentity/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Mock is the in-memory backend for user-assigned managed identities.
type Mock struct {
	containers.Reporter

	mu    sync.RWMutex
	store *memstore.Store[driver.Identity]
	// fics holds federated identity credentials keyed by ficKey.
	fics *memstore.Store[driver.FederatedCredential]

	// tenantID is the single AAD tenant this estate belongs to. Every identity
	// reports it, matching real Azure where all identities in a subscription
	// share one tenant. Minted once and persisted so it survives a restart.
	tenantID string

	writes *memstore.Counter // of the whole state, for Generation
}

// New creates an empty managed-identity mock.
func New(_ *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:   writes,
		store:    memstore.New[driver.Identity](counted),
		fics:     memstore.New[driver.FederatedCredential](counted),
		tenantID: idgen.UUID(),
	}
}

// key is the case-insensitive store key for an identity.
func key(sub, rg, name string) string {
	return strings.ToLower("/subscriptions/" + sub +
		"/resourceGroups/" + rg +
		"/providers/" + driver.ProviderNamespace +
		"/" + driver.ResourceType +
		"/" + name)
}

// CreateOrUpdate creates a new identity or updates an existing one. The three
// ids are minted only on first create and preserved across updates; only
// Location and Tags are mutable. It returns the stored identity and whether it
// was newly created.
func (m *Mock) CreateOrUpdate(_ context.Context, sub, rg, name string, in driver.Input) (driver.Identity, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	k := key(sub, rg, name)

	id, existed := m.store.Get(k)
	created := !existed

	if created {
		id = driver.Identity{
			Subscription: sub, ResourceGroup: rg, Name: name,
			ClientID:    idgen.UUID(),
			PrincipalID: idgen.UUID(),
			TenantID:    m.tenantID,
		}
	}

	id.Location = in.Location
	id.Tags = maps.Clone(in.Tags)

	m.store.Set(k, id)

	return id, created, nil
}

// Get returns the identity, or a NotFound error.
func (m *Mock) Get(_ context.Context, sub, rg, name string) (driver.Identity, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	id, ok := m.store.Get(key(sub, rg, name))
	if !ok {
		return driver.Identity{}, cerrors.Newf(cerrors.NotFound, "managed identity %q not found", name)
	}

	return id, nil
}

// Delete removes the identity, reporting whether it existed.
func (m *Mock) Delete(ctx context.Context, sub, rg, name string) (_ bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, sub, rg, "Microsoft.ManagedIdentity/userAssignedIdentities", name)

	m.mu.Lock()
	defer m.mu.Unlock()

	k := key(sub, rg, name)
	m.deleteFICsUnder(k)

	return m.store.Delete(k), nil
}

// ListByResourceGroup returns every identity in the given resource group,
// sorted by name.
func (m *Mock) ListByResourceGroup(_ context.Context, sub, rg string) ([]driver.Identity, error) {
	return m.filter(func(id driver.Identity) bool {
		return strings.EqualFold(id.Subscription, sub) && strings.EqualFold(id.ResourceGroup, rg)
	}), nil
}

// ListBySubscription returns every identity in the subscription, sorted by name.
func (m *Mock) ListBySubscription(_ context.Context, sub string) ([]driver.Identity, error) {
	return m.filter(func(id driver.Identity) bool {
		return strings.EqualFold(id.Subscription, sub)
	}), nil
}

// DiscoverIdentities returns every stored identity, for the inventory walk.
func (m *Mock) DiscoverIdentities(_ context.Context) ([]driver.Identity, error) {
	return m.filter(func(driver.Identity) bool { return true }), nil
}

// Purge deletes every identity under sub/rg, so a resource-group
// delete cascades into its identities.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for k, id := range m.store.All() {
		if strings.EqualFold(id.Subscription, in.Subscription) && strings.EqualFold(id.ResourceGroup, in.ResourceGroup) {
			m.deleteFICsUnder(k)
			m.store.Delete(k)
		}
	}

	return nil
}

// filter returns the identities matching pred, sorted by name for a stable
// listing order.
func (m *Mock) filter(pred func(driver.Identity) bool) []driver.Identity {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var out []driver.Identity

	for _, id := range m.store.All() {
		if pred(id) {
			out = append(out, id)
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out
}
