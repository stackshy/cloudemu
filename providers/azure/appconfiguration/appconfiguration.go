// Package appconfiguration provides an in-memory mock of Azure App Configuration
// (Microsoft.AppConfiguration/configurationStores), the ARM control plane only.
// It manages the configuration-store resource lifecycle
// (create/update/get/delete/list) and the listKeys / regenerateKey actions; the
// configuration data plane (the *.azconfig.io key-value store served from a
// separate endpoint) is out of scope.
//
// A configuration store carries a set of computed, service-minted fields that
// MUST stay stable for the lifetime of the resource so infrastructure-as-code
// tools (Terraform's azurerm_app_configuration) see no drift on re-plan:
//   - endpoint: "https://<name>.azconfig.io", deterministic from the name.
//   - provisioningState: "Succeeded" once provisioning completes.
//   - the four access keys (Primary, Secondary, Primary Read Only, Secondary
//     Read Only), each an id, secret value and connection string.
//   - identity.principalId / identity.tenantId for a system-assigned identity.
//
// Every computed field is derived deterministically from the resource identity,
// so the same resource always reports the same values, across gets, patches,
// listKeys and a snapshot/restore.
package appconfiguration

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"maps"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/appconfiguration/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	// stateSucceeded is the terminal provisioning state a synchronous ARM PUT
	// reaches immediately.
	stateSucceeded = "Succeeded"
	// endpointSuffix is the fixed tail of every store endpoint; real Azure emits
	// "https://<name>.azconfig.io".
	endpointSuffix = "azconfig.io"
	// keyIDLen is the length (in hex chars) of an access-key id, matching the
	// 16-char uppercase ids real Azure mints (e.g. "439AD01B4BE67DB1").
	keyIDLen = 16
)

// Mock is the in-memory backend for configuration stores.
type Mock struct {
	containers.Reporter

	mu    sync.RWMutex
	store *memstore.Store[*driver.ConfigurationStore]
	clock config.Clock

	// tenantID is the single AAD tenant this estate belongs to; every
	// system-assigned identity reports it. Deterministic, so it survives a
	// restart without being persisted.
	tenantID string

	writes *memstore.Counter // of the whole state, for Generation
}

// New creates an empty configuration-store mock.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:   writes,
		store:    memstore.New[*driver.ConfigurationStore](counted),
		clock:    opts.Clock,
		tenantID: idgen.SyntheticGUID("cloudemu/azure/tenant"),
	}
}

// key is the case-insensitive store key for a resource.
func key(sub, rg, name string) string {
	return strings.ToLower(idgen.AzureID(sub, rg, driver.ProviderNamespace, driver.ResourceType, name))
}

// CreateOrUpdate creates a new configuration store or updates an existing one.
// The computed fields (endpoint, keys, identity ids, creationDate) are minted
// once at create and preserved across updates, so they stay stable. Location is
// immutable in real Azure and is preserved on update. It returns the stored
// resource and whether it was newly created.
func (m *Mock) CreateOrUpdate(_ context.Context, sub, rg, name string, in *driver.Input) (driver.ConfigurationStore, bool, error) {
	if err := validate(sub, rg, name, in); err != nil {
		return driver.ConfigurationStore{}, false, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	k := key(sub, rg, name)

	existing, existed := m.store.Get(k)
	created := !existed

	s := driver.ConfigurationStore{Subscription: sub, ResourceGroup: rg, Name: name, Location: in.Location}

	var back *driver.ConfigurationStore

	if !existed {
		var err error
		if back, err = m.writable(sub, rg, name, in); err != nil {
			return driver.ConfigurationStore{}, false, err
		}
	}

	switch {
	case existed && strings.EqualFold(in.CreateMode, createModeRecover):
		// A repeated recovery changes nothing.
		return clone(existing), false, nil
	case existed:
		s = *existing
	case back != nil:
		// A recovered store keeps its keys and settings.
		m.store.Delete(deletedKey(name))
		m.store.Set(k, back)

		return clone(back), true, nil
	default:
		mintComputed(&s, sub, rg, name, m.clock.Now())
	}

	applyInput(&s, in)
	s.Identity = m.resolveIdentity(in.Identity, sub, rg, name)

	m.store.Set(k, &s)

	return clone(&s), created, nil
}

// Get returns the resource, or a NotFound error.
func (m *Mock) Get(_ context.Context, sub, rg, name string) (driver.ConfigurationStore, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	s, ok := m.store.Get(key(sub, rg, name))
	if !ok {
		return driver.ConfigurationStore{}, cerrors.Newf(cerrors.NotFound, "configuration store %q not found", name)
	}

	return clone(s), nil
}

// RegenerateKey returns the store and its access key with the given id. Keys are
// derived from the store, so the value stays the same.
func (m *Mock) RegenerateKey(ctx context.Context, sub, rg, name, id string) (driver.ConfigurationStore, driver.AccessKey, error) {
	s, err := m.Get(ctx, sub, rg, name)
	if err != nil {
		return driver.ConfigurationStore{}, driver.AccessKey{}, err
	}

	for i := range s.Keys {
		if s.Keys[i].Name == id {
			return s, s.Keys[i], nil
		}
	}

	return driver.ConfigurationStore{}, driver.AccessKey{},
		cerrors.NewReason(cerrors.NotFound, "KeyNotFound", "access key "+id+" not found")
}

// Delete removes the resource, reporting whether it existed.
func (m *Mock) Delete(ctx context.Context, sub, rg, name string) (_ bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, sub, rg, "Microsoft.AppConfiguration/configurationStores", name)

	m.mu.Lock()
	defer m.mu.Unlock()

	return m.remove(key(sub, rg, name)), nil
}

// ListByResourceGroup returns every resource in the group, sorted by name.
func (m *Mock) ListByResourceGroup(_ context.Context, sub, rg string) ([]driver.ConfigurationStore, error) {
	return m.filter(func(s *driver.ConfigurationStore) bool {
		return strings.EqualFold(s.Subscription, sub) && strings.EqualFold(s.ResourceGroup, rg)
	}), nil
}

// ListBySubscription returns every resource in the subscription, sorted by name.
func (m *Mock) ListBySubscription(_ context.Context, sub string) ([]driver.ConfigurationStore, error) {
	return m.filter(func(s *driver.ConfigurationStore) bool {
		return strings.EqualFold(s.Subscription, sub)
	}), nil
}

// DiscoverConfigurationStores returns every stored resource, for the inventory
// walk.
func (m *Mock) DiscoverConfigurationStores(_ context.Context) ([]driver.ConfigurationStore, error) {
	return m.filter(func(*driver.ConfigurationStore) bool { return true }), nil
}

// Purge deletes every configuration store under sub/rg, so a
// resource-group delete cascades into its stores.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for k, s := range m.store.All() {
		if !isDeleted(s) && strings.EqualFold(s.Subscription, in.Subscription) && strings.EqualFold(s.ResourceGroup, in.ResourceGroup) {
			m.remove(k)
		}
	}

	return nil
}

// filter returns the resources matching pred, sorted by name for a stable order.
func (m *Mock) filter(pred func(*driver.ConfigurationStore) bool) []driver.ConfigurationStore {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var out []driver.ConfigurationStore

	for _, s := range m.store.All() {
		if !isDeleted(s) && pred(s) {
			out = append(out, clone(s))
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out
}

// applyInput overlays the mutable request fields onto s, leaving the computed
// fields untouched.
func applyInput(s *driver.ConfigurationStore, in *driver.Input) {
	s.Tags = maps.Clone(in.Tags)
	s.Sku = clonePtrSku(in.Sku)
	s.DisableLocalAuth = clonePtrBool(in.DisableLocalAuth)
	s.EnablePurgeProtection = clonePtrBool(in.EnablePurgeProtection)
	s.PublicNetworkAccess = in.PublicNetworkAccess
	s.SoftDeleteRetentionInDays = clonePtrInt(in.SoftDeleteRetentionInDays)
	s.Encryption = cloneEncryption(in.Encryption)
	s.DataPlaneProxy = cloneDataPlaneProxy(in.DataPlaneProxy)
}

// mintComputed fills the stable, service-minted fields once, at create.
func mintComputed(s *driver.ConfigurationStore, sub, rg, name string, now time.Time) {
	id := strings.ToLower(idgen.AzureID(sub, rg, driver.ProviderNamespace, driver.ResourceType, name))
	s.Endpoint = "https://" + strings.ToLower(name) + "." + endpointSuffix
	s.ProvisioningState = stateSucceeded
	s.CreationDate = now.UTC().Format(time.RFC3339)
	s.Keys = mintKeys(id)
}

// mintKeys derives the four deterministic access keys real Azure returns:
// Primary and Secondary (read-write) plus their read-only counterparts.
func mintKeys(id string) []driver.AccessKey {
	return []driver.AccessKey{
		{ID: keyID("primary/" + id), Name: "Primary", Value: keySecret("primary/" + id), ReadOnly: false},
		{ID: keyID("secondary/" + id), Name: "Secondary", Value: keySecret("secondary/" + id), ReadOnly: false},
		{ID: keyID("primary-ro/" + id), Name: "Primary Read Only", Value: keySecret("primary-ro/" + id), ReadOnly: true},
		{ID: keyID("secondary-ro/" + id), Name: "Secondary Read Only", Value: keySecret("secondary-ro/" + id), ReadOnly: true},
	}
}

// keyID derives a stable 16-hex-character uppercase access-key id from a seed.
func keyID(seed string) string {
	h := strings.ToUpper(strings.ReplaceAll(idgen.SyntheticGUID(seed), "-", ""))

	return h[:keyIDLen]
}

// keySecret derives a stable base64 access-key secret from a seed.
func keySecret(seed string) string {
	sum := sha256.Sum256([]byte(seed))

	return base64.StdEncoding.EncodeToString(sum[:])
}

// resolveIdentity normalizes an incoming managed identity, synthesizing the
// deterministic ids Azure mints on assignment. A nil or "None" identity resolves
// to nil.
func (m *Mock) resolveIdentity(in *driver.Identity, sub, rg, name string) *driver.Identity {
	if in == nil || in.Type == "" || strings.EqualFold(in.Type, "None") {
		return nil
	}

	out := &driver.Identity{Type: in.Type}

	if strings.Contains(strings.ToLower(in.Type), "systemassigned") {
		id := strings.ToLower(idgen.AzureID(sub, rg, driver.ProviderNamespace, driver.ResourceType, name))
		out.PrincipalID = idgen.SyntheticGUID("principal/" + id)
		out.TenantID = m.tenantID
	}

	if len(in.UserAssigned) > 0 {
		out.UserAssigned = make(map[string]driver.UserAssignedValue, len(in.UserAssigned))
		for uaID := range in.UserAssigned {
			out.UserAssigned[uaID] = driver.UserAssignedValue{
				PrincipalID: idgen.SyntheticGUID("ua-principal/" + strings.ToLower(uaID)),
				ClientID:    idgen.SyntheticGUID("ua-client/" + strings.ToLower(uaID)),
			}
		}
	}

	return out
}

// validate rejects a create/update with missing required fields.
func validate(sub, rg, name string, in *driver.Input) error {
	switch {
	case sub == "":
		return cerrors.New(cerrors.InvalidArgument, "subscription is required")
	case rg == "":
		return cerrors.New(cerrors.InvalidArgument, "resource group is required")
	case name == "":
		return cerrors.New(cerrors.InvalidArgument, "configuration store name is required")
	case in.Location == "":
		return cerrors.New(cerrors.InvalidArgument, "location is required")
	default:
		return nil
	}
}

const defaultSoftDeleteRetentionInDays = 7

// clone deep-copies a stored resource so callers never alias the backing store.
func clone(s *driver.ConfigurationStore) driver.ConfigurationStore {
	out := *s
	out.Tags = maps.Clone(s.Tags)
	out.Sku = clonePtrSku(s.Sku)
	out.DisableLocalAuth = orDefault(s.DisableLocalAuth, false)
	out.EnablePurgeProtection = orDefault(s.EnablePurgeProtection, false)
	out.SoftDeleteRetentionInDays = retention(s)
	out.Encryption = cloneEncryption(s.Encryption)
	out.DataPlaneProxy = cloneDataPlaneProxy(s.DataPlaneProxy)
	out.Keys = append([]driver.AccessKey(nil), s.Keys...)

	if s.Identity != nil {
		id := *s.Identity
		id.UserAssigned = maps.Clone(s.Identity.UserAssigned)
		out.Identity = &id
	}

	return out
}

func orDefault[T any](p *T, def T) *T {
	if p != nil {
		def = *p
	}

	return &def
}

func clonePtrSku(in *driver.Sku) *driver.Sku {
	if in == nil {
		return nil
	}

	out := *in

	return &out
}

func clonePtrBool(in *bool) *bool {
	if in == nil {
		return nil
	}

	v := *in

	return &v
}

func clonePtrInt(in *int) *int {
	if in == nil {
		return nil
	}

	v := *in

	return &v
}

func cloneEncryption(in *driver.Encryption) *driver.Encryption {
	if in == nil {
		return nil
	}

	out := &driver.Encryption{}

	if in.KeyVaultProperties != nil {
		kvp := *in.KeyVaultProperties
		out.KeyVaultProperties = &kvp
	}

	return out
}

func cloneDataPlaneProxy(in *driver.DataPlaneProxy) *driver.DataPlaneProxy {
	if in == nil {
		return nil
	}

	out := *in

	return &out
}
