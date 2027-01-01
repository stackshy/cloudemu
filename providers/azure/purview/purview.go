// Package purview provides an in-memory mock of Microsoft Purview
// (Microsoft.Purview/accounts), the ARM control plane only. It manages the
// Purview account lifecycle (create/update/get/delete/list/listKeys); the data
// plane (the purview.azure.com Atlas catalog, scan and guardian APIs) is out of
// scope.
//
// The resource carries a set of computed, service-minted fields that MUST stay
// stable for the lifetime of the resource so infrastructure-as-code tools
// (Terraform's azurerm_purview_account) see no drift on re-plan:
//   - endpoints.catalog / .guardian / .scan: "https://<name>.purview.azure.com/<api>",
//     deterministic from the account name.
//   - managedResources.resourceGroup / .storageAccount / .eventHubNamespace:
//     deterministic ARM ids under the managed resource group.
//   - managedResourceGroupName: "managed-rg-<name>" when the request omits it.
//   - atlasKafkaPrimaryEndpoint / secondaryEndpoint (via ListKeys): deterministic
//     connection strings.
//   - provisioningState: "Succeeded" once provisioning completes.
//   - identity.principalId / identity.tenantId for a system-assigned identity.
//
// Every computed field is derived deterministically from the resource identity,
// so the same resource always reports the same values, across gets, patches and
// a snapshot/restore.
package purview

import (
	"context"
	"fmt"
	"maps"
	"sort"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/purview/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	// stateSucceeded is the terminal provisioning state a synchronous ARM PUT
	// reaches immediately.
	stateSucceeded = "Succeeded"
	// endpointSuffix is the fixed host of every Purview account endpoint; real
	// Azure emits "https://<name>.purview.azure.com/<catalog|scan|guardian>".
	endpointSuffix = "purview.azure.com"
	// enabled / disabled are the ARM enum values for publicNetworkAccess and
	// managedEventHubState.
	enabled  = "Enabled"
	disabled = "Disabled"
	// defaultSkuName is the sku a Purview account defaults to.
	defaultSkuName = "Standard"
	// defaultSkuCapacity is the capacity a Purview account defaults to.
	defaultSkuCapacity = 1
	// managedRGPrefix is prepended to the account name to derive the default
	// managed resource group name when the request omits one.
	managedRGPrefix = "managed-rg-"
	// storageHashLen / ehHashLen cap the deterministic name suffixes so the
	// generated storage account (24-char lowercase limit) and event hub namespace
	// stay within Azure's name bounds.
	storageHashLen = 16
	ehHashLen      = 12
)

// Mock is the in-memory backend for Purview account resources.
type Mock struct {
	containers.Reporter

	mu    sync.RWMutex
	store *memstore.Store[*driver.Account]

	// tenantID is the single AAD tenant this estate belongs to; every
	// system-assigned identity reports it. Deterministic, so it survives a
	// restart without being persisted.
	tenantID string

	writes *memstore.Counter // of the whole state, for Generation
}

// New creates an empty Purview mock.
func New(_ *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:   writes,
		store:    memstore.New[*driver.Account](counted),
		tenantID: idgen.SyntheticGUID("cloudemu/azure/tenant"),
	}
}

// key is the case-insensitive store key for a resource.
func key(sub, rg, name string) string {
	return strings.ToLower(idgen.AzureID(sub, rg, driver.ProviderNamespace, driver.ResourceType, name))
}

// CreateOrUpdate creates a new Purview account or updates an existing one. The
// computed fields (endpoints, managedResources, identity ids) are minted
// deterministically so they stay stable across updates. Location and the managed
// resource group name are immutable and preserved on update. It returns the
// stored resource and whether it was newly created.
func (m *Mock) CreateOrUpdate(_ context.Context, sub, rg, name, location string, in *driver.Input) (driver.Account, bool, error) {
	if err := validate(sub, rg, name); err != nil {
		return driver.Account{}, false, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	k := key(sub, rg, name)

	existing, existed := m.store.Get(k)
	created := !existed

	var s driver.Account
	if existed {
		s = *existing
	} else {
		s = newAccount(sub, rg, name, location)
	}

	applyInput(&s, in, created)

	// Identity is re-resolved only when the request supplies one; a PATCH that
	// omits identity preserves the stored value (an explicit "None" clears it).
	if in.Identity != nil {
		s.Identity = m.resolveIdentity(in.Identity, sub, rg, name)
	}

	mintComputed(&s)

	m.store.Set(k, &s)

	return clone(&s), created, nil
}

// newAccount seeds a fresh resource with its immutable identity, location and the
// ARM default toggle values.
func newAccount(sub, rg, name, location string) driver.Account {
	return driver.Account{
		Subscription:             sub,
		ResourceGroup:            rg,
		Name:                     name,
		Location:                 location,
		PublicNetworkAccess:      enabled,
		ManagedEventHubState:     disabled,
		ManagedResourceGroupName: managedRGPrefix + name,
		Sku:                      &driver.Sku{Name: defaultSkuName, Capacity: defaultSkuCapacity},
		ProvisioningState:        stateSucceeded,
	}
}

// Get returns the resource, or a NotFound error.
func (m *Mock) Get(_ context.Context, sub, rg, name string) (driver.Account, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	s, ok := m.store.Get(key(sub, rg, name))
	if !ok {
		return driver.Account{}, cerrors.Newf(cerrors.NotFound, "purview account %q not found", name)
	}

	return clone(s), nil
}

// ListKeys returns the deterministic Atlas Kafka connection strings for the
// account, or a NotFound error. Real Azure mints per-account keys; here they are
// derived from the name so they are stable across reads.
func (m *Mock) ListKeys(_ context.Context, sub, rg, name string) (driver.Keys, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if _, ok := m.store.Get(key(sub, rg, name)); !ok {
		return driver.Keys{}, cerrors.Newf(cerrors.NotFound, "purview account %q not found", name)
	}

	return keysFor(name), nil
}

// Delete removes the resource, reporting whether it existed.
func (m *Mock) Delete(ctx context.Context, sub, rg, name string) (_ bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, sub, rg, "Microsoft.Purview/accounts", name)

	m.mu.Lock()
	defer m.mu.Unlock()

	return m.store.Delete(key(sub, rg, name)), nil
}

// ListByResourceGroup returns every resource in the group, sorted by name.
func (m *Mock) ListByResourceGroup(_ context.Context, sub, rg string) ([]driver.Account, error) {
	return m.filter(func(s *driver.Account) bool {
		return strings.EqualFold(s.Subscription, sub) && strings.EqualFold(s.ResourceGroup, rg)
	}), nil
}

// ListBySubscription returns every resource in the subscription, sorted by name.
func (m *Mock) ListBySubscription(_ context.Context, sub string) ([]driver.Account, error) {
	return m.filter(func(s *driver.Account) bool {
		return strings.EqualFold(s.Subscription, sub)
	}), nil
}

// DiscoverAccounts returns every stored resource, for the inventory walk.
func (m *Mock) DiscoverAccounts(_ context.Context) ([]driver.Account, error) {
	return m.filter(func(*driver.Account) bool { return true }), nil
}

// Purge deletes every Purview account under sub/rg, so a
// resource-group delete cascades into its accounts.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for k, s := range m.store.All() {
		if strings.EqualFold(s.Subscription, in.Subscription) && strings.EqualFold(s.ResourceGroup, in.ResourceGroup) {
			m.store.Delete(k)
		}
	}

	return nil
}

// filter returns the resources matching pred, sorted by name for a stable order.
func (m *Mock) filter(pred func(*driver.Account) bool) []driver.Account {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var out []driver.Account

	for _, s := range m.store.All() {
		if pred(s) {
			out = append(out, clone(s))
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out
}

// applyInput overlays the mutable request fields onto s, leaving the computed
// fields and the immutable location untouched. A nil pointer field means "not
// supplied": the stored value is preserved.
func applyInput(s *driver.Account, in *driver.Input, created bool) {
	if in.Tags != nil {
		s.Tags = maps.Clone(in.Tags)
	}

	if in.Sku != nil {
		s.Sku = &driver.Sku{Name: skuName(in.Sku.Name), Capacity: skuCapacity(in.Sku.Capacity)}
	}

	overlayEnum(&s.PublicNetworkAccess, in.PublicNetworkAccess)
	overlayEnum(&s.ManagedEventHubState, in.ManagedEventHubState)

	// The managed resource group name is fixed once at create (ForceNew in
	// Terraform); it is adopted from the request only on create, never on a
	// subsequent update, so the computed managedResources stay stable.
	if created && in.ManagedResourceGroupName != nil && *in.ManagedResourceGroupName != "" {
		s.ManagedResourceGroupName = *in.ManagedResourceGroupName
	}
}

// skuName / skuCapacity default a partially-specified sku to the standard tier.
func skuName(name string) string {
	if name == "" {
		return defaultSkuName
	}

	return name
}

func skuCapacity(capacity int) int {
	if capacity <= 0 {
		return defaultSkuCapacity
	}

	return capacity
}

// overlayEnum copies a supplied non-empty toggle value onto dst.
func overlayEnum(dst, in *string) {
	if in != nil && *in != "" {
		*dst = normalizeEnum(*in)
	}
}

// mintComputed fills the stable, service-minted fields. Every value is derived
// deterministically from the stored identity, so it never changes on a read.
func mintComputed(s *driver.Account) {
	s.ProvisioningState = stateSucceeded

	if s.ManagedResourceGroupName == "" {
		s.ManagedResourceGroupName = managedRGPrefix + s.Name
	}

	if s.FriendlyName == "" {
		s.FriendlyName = s.Name
	}

	if s.Sku == nil {
		s.Sku = &driver.Sku{Name: defaultSkuName, Capacity: defaultSkuCapacity}
	}

	s.Endpoints = endpointsFor(s.Name)
	s.ManagedResources = managedResourcesFor(s.Subscription, s.ManagedResourceGroupName, s.Name)
}

// endpointsFor builds the deterministic account endpoints, matching the real
// "https://<name>.purview.azure.com/<api>" shape.
func endpointsFor(name string) *driver.Endpoints {
	host := fmt.Sprintf("https://%s.%s", strings.ToLower(name), endpointSuffix)

	return &driver.Endpoints{
		Catalog:  host + "/catalog",
		Guardian: host + "/guardian",
		Scan:     host + "/scan",
	}
}

// managedResourcesFor mints the deterministic ARM ids of the resources Azure
// provisions in the account's managed resource group.
func managedResourcesFor(sub, managedRG, name string) *driver.ManagedResources {
	rgID := fmt.Sprintf("/subscriptions/%s/resourceGroups/%s", sub, managedRG)

	return &driver.ManagedResources{
		ResourceGroup: rgID,
		StorageAccount: fmt.Sprintf("%s/providers/Microsoft.Storage/storageAccounts/scan%s",
			rgID, hash(storageHashLen, "purview-storage/"+strings.ToLower(name))),
		EventHubNamespace: fmt.Sprintf("%s/providers/Microsoft.EventHub/namespaces/Atlas-%s",
			rgID, hash(ehHashLen, "purview-eventhub/"+strings.ToLower(name))),
	}
}

// keysFor mints the deterministic Atlas Kafka connection strings ListKeys
// returns for the account.
func keysFor(name string) driver.Keys {
	host := "atlas-" + hash(ehHashLen, "purview-eventhub/"+strings.ToLower(name)) + ".servicebus.windows.net:9093"
	primary := hash(0, "purview-kafka-primary/"+strings.ToLower(name))
	secondary := hash(0, "purview-kafka-secondary/"+strings.ToLower(name))

	return driver.Keys{
		AtlasKafkaPrimaryEndpoint: fmt.Sprintf(
			"Endpoint=sb://%s;SharedAccessKeyName=RootManageSharedAccessKey;SharedAccessKey=%s", host, primary),
		AtlasKafkaSecondaryEndpoint: fmt.Sprintf(
			"Endpoint=sb://%s;SharedAccessKeyName=RootManageSharedAccessKey;SharedAccessKey=%s", host, secondary),
	}
}

// hash returns the hyphen-stripped SyntheticGUID for seed, truncated to n
// characters (n <= 0 returns the full value).
func hash(n int, seed string) string {
	h := strings.ReplaceAll(idgen.SyntheticGUID(seed), "-", "")
	if n > 0 && len(h) > n {
		h = h[:n]
	}

	return h
}

// normalizeEnum canonicalizes a toggle value to the ARM "Enabled"/"Disabled"
// casing, leaving any other value untouched.
func normalizeEnum(v string) string {
	switch {
	case strings.EqualFold(v, enabled):
		return enabled
	case strings.EqualFold(v, disabled):
		return disabled
	default:
		return v
	}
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
		for id := range in.UserAssigned {
			out.UserAssigned[id] = driver.UserAssignedValue{
				PrincipalID: idgen.SyntheticGUID("ua-principal/" + strings.ToLower(id)),
				ClientID:    idgen.SyntheticGUID("ua-client/" + strings.ToLower(id)),
			}
		}
	}

	return out
}

// validate rejects a create/update with missing required identity fields.
func validate(sub, rg, name string) error {
	switch {
	case sub == "":
		return cerrors.New(cerrors.InvalidArgument, "subscription is required")
	case rg == "":
		return cerrors.New(cerrors.InvalidArgument, "resource group is required")
	case name == "":
		return cerrors.New(cerrors.InvalidArgument, "purview account name is required")
	default:
		return nil
	}
}

// clone deep-copies a stored resource so callers never alias the backing store.
func clone(s *driver.Account) driver.Account {
	out := *s
	out.Tags = maps.Clone(s.Tags)

	if s.Sku != nil {
		sku := *s.Sku
		out.Sku = &sku
	}

	if s.Endpoints != nil {
		ep := *s.Endpoints
		out.Endpoints = &ep
	}

	if s.ManagedResources != nil {
		mr := *s.ManagedResources
		out.ManagedResources = &mr
	}

	if s.Identity != nil {
		id := *s.Identity
		id.UserAssigned = maps.Clone(s.Identity.UserAssigned)
		out.Identity = &id
	}

	return out
}
