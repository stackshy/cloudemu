// Package communication provides an in-memory mock of Azure Communication
// Services (Microsoft.Communication/communicationServices), the ARM control
// plane only. It manages the communicationServices resource lifecycle
// (create/update/get/delete/list) and the listKeys / regenerateKey actions; the
// data plane (sending SMS/email/chat, calling, phone numbers) is out of scope.
//
// A Communication Services resource is GLOBAL: its ARM location is always
// "global", not an Azure region. Where the data is stored at rest is instead
// carried by properties.dataLocation (e.g. "United States"), which is REQUIRED
// at create and IMMUTABLE thereafter.
//
// The resource carries a set of computed, service-minted fields that MUST stay
// stable for the lifetime of the resource so infrastructure-as-code tools
// (Terraform's azurerm_communication_service) see no drift on re-plan:
//   - hostName: "<name>.communication.azure.com", deterministic from the name.
//   - immutableResourceId: a stable GUID minted once at create.
//   - provisioningState: "Succeeded" once provisioning completes.
//   - primaryKey / secondaryKey and their connection strings.
//   - identity.principalId / identity.tenantId for a system-assigned identity.
//
// Every computed field is derived deterministically from the resource identity,
// so the same resource always reports the same values, across gets, patches,
// listKeys and a snapshot/restore.
package communication

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/communication/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	// stateSucceeded is the terminal provisioning state a synchronous ARM PUT
	// reaches immediately.
	stateSucceeded = "Succeeded"
	// hostNameSuffix is the fixed tail of every communicationServices hostname;
	// real Azure emits "<name>.communication.azure.com" (the same host the
	// connection string endpoint embeds).
	hostNameSuffix = "communication.azure.com"
	// locationGlobal is the only ARM location a Communication Services resource
	// ever has: this resource type is global, not regional.
	locationGlobal = "global"
	// defaultVersion is the reported Communication Services resource version.
	defaultVersion = "1.0.0"
)

var _ driver.CommunicationServices = (*Mock)(nil)

// Mock is the in-memory backend for communicationServices resources.
type Mock struct {
	containers.Reporter

	mu    sync.RWMutex
	store *memstore.Store[*driver.Communication]

	// tenantID is the single AAD tenant this estate belongs to; every
	// system-assigned identity reports it. Deterministic, so it survives a
	// restart without being persisted.
	tenantID string

	writes *memstore.Counter // of the whole state, for Generation
}

// New creates an empty communicationServices mock.
func New(_ *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:   writes,
		store:    memstore.New[*driver.Communication](counted),
		tenantID: idgen.SyntheticGUID("cloudemu/azure/tenant"),
	}
}

// key is the case-insensitive store key for a resource.
func key(sub, rg, name string) string {
	return strings.ToLower(idgen.AzureID(sub, rg, driver.ProviderNamespace, driver.ResourceType, name))
}

// CreateOrUpdate creates a new communicationServices resource or updates an
// existing one. The computed fields (hostName, immutableResourceId, keys,
// identity ids) are minted once at create and preserved across updates, so they
// stay stable. Location is always "global" and dataLocation is immutable: both
// are preserved on update. It returns the stored resource and whether it was
// newly created.
func (m *Mock) CreateOrUpdate(_ context.Context, sub, rg, name string, in *driver.Input) (driver.Communication, bool, error) {
	if err := validate(sub, rg, name, in); err != nil {
		return driver.Communication{}, false, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	k := key(sub, rg, name)

	existing, existed := m.store.Get(k)
	created := !existed

	s := driver.Communication{Subscription: sub, ResourceGroup: rg, Name: name}
	if existed {
		s = *existing
	} else {
		// dataLocation is immutable: it is captured once, at create.
		s.DataLocation = in.DataLocation
		mintComputed(&s, sub, rg, name)
	}

	// The resource is global and dataLocation never changes after create.
	s.Location = locationGlobal

	applyInput(&s, in)
	s.Identity = m.resolveIdentity(in.Identity, sub, rg, name)

	m.store.Set(k, &s)

	return clone(&s), created, nil
}

// Get returns the resource, or a NotFound error.
func (m *Mock) Get(_ context.Context, sub, rg, name string) (driver.Communication, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	s, ok := m.store.Get(key(sub, rg, name))
	if !ok {
		return driver.Communication{}, cerrors.Newf(cerrors.NotFound, "communicationServices %q not found", name)
	}

	return clone(s), nil
}

// Delete removes the resource, reporting whether it existed.
func (m *Mock) Delete(ctx context.Context, sub, rg, name string) (_ bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, sub, rg, "Microsoft.Communication/communicationServices", name)

	m.mu.Lock()
	defer m.mu.Unlock()

	return m.store.Delete(key(sub, rg, name)), nil
}

// ListByResourceGroup returns every resource in the group, sorted by name.
func (m *Mock) ListByResourceGroup(_ context.Context, sub, rg string) ([]driver.Communication, error) {
	return m.filter(func(s *driver.Communication) bool {
		return strings.EqualFold(s.Subscription, sub) && strings.EqualFold(s.ResourceGroup, rg)
	}), nil
}

// ListBySubscription returns every resource in the subscription, sorted by name.
func (m *Mock) ListBySubscription(_ context.Context, sub string) ([]driver.Communication, error) {
	return m.filter(func(s *driver.Communication) bool {
		return strings.EqualFold(s.Subscription, sub)
	}), nil
}

// RegenerateKey rotates either the Primary or Secondary access key of an
// existing resource, leaving the other key untouched, and persists the change.
func (m *Mock) RegenerateKey(_ context.Context, sub, rg, name, keyType string) (driver.Communication, error) {
	var rotatePrimary bool
	switch {
	case strings.EqualFold(keyType, "Primary"):
		rotatePrimary = true
	case strings.EqualFold(keyType, "Secondary"):
		rotatePrimary = false
	default:
		return driver.Communication{}, cerrors.Newf(cerrors.InvalidArgument, "invalid keyType %q: must be Primary or Secondary", keyType)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	k := key(sub, rg, name)
	existing, ok := m.store.Get(k)
	if !ok {
		return driver.Communication{}, cerrors.Newf(cerrors.NotFound, "communicationServices %q not found", name)
	}

	s := *existing
	seq := m.writes.Load() + 1
	if rotatePrimary {
		next := mintKey(fmt.Sprintf("primary/%s/regen/%d", k, seq))
		for next == s.PrimaryKey {
			seq++
			next = mintKey(fmt.Sprintf("primary/%s/regen/%d", k, seq))
		}
		s.PrimaryKey = next
	} else {
		next := mintKey(fmt.Sprintf("secondary/%s/regen/%d", k, seq))
		for next == s.SecondaryKey {
			seq++
			next = mintKey(fmt.Sprintf("secondary/%s/regen/%d", k, seq))
		}
		s.SecondaryKey = next
	}

	m.store.Set(k, &s)

	return clone(&s), nil
}

// DiscoverCommunication returns every stored resource, for the inventory walk.
func (m *Mock) DiscoverCommunication(_ context.Context) ([]driver.Communication, error) {
	return m.filter(func(*driver.Communication) bool { return true }), nil
}

// Purge deletes every communicationServices resource under sub/rg,
// so a resource-group delete cascades into its communicationServices resources.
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
func (m *Mock) filter(pred func(*driver.Communication) bool) []driver.Communication {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var out []driver.Communication

	for _, s := range m.store.All() {
		if pred(s) {
			out = append(out, clone(s))
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out
}

// applyInput overlays the mutable request fields onto s, leaving the computed
// fields and the immutable dataLocation untouched.
func applyInput(s *driver.Communication, in *driver.Input) {
	s.Tags = maps.Clone(in.Tags)
	s.NotificationHubID = in.NotificationHubID
	s.LinkedDomains = slices.Clone(in.LinkedDomains)
}

// mintComputed fills the stable, service-minted fields once, at create.
func mintComputed(s *driver.Communication, sub, rg, name string) {
	id := strings.ToLower(idgen.AzureID(sub, rg, driver.ProviderNamespace, driver.ResourceType, name))
	s.HostName = strings.ToLower(name) + "." + hostNameSuffix
	s.ImmutableResourceID = idgen.SyntheticGUID("immutable/" + id)
	s.Version = defaultVersion
	s.ProvisioningState = stateSucceeded
	s.PrimaryKey = mintKey("primary/" + id)
	s.SecondaryKey = mintKey("secondary/" + id)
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

// mintKey derives a stable, base64-encoded 32-byte access key from a seed, the
// shape a real Communication Services access key takes.
func mintKey(seed string) string {
	h := strings.ReplaceAll(idgen.SyntheticGUID(seed), "-", "") +
		strings.ReplaceAll(idgen.SyntheticGUID(seed+"#2"), "-", "")

	raw, err := hex.DecodeString(h)
	if err != nil {
		return base64.StdEncoding.EncodeToString([]byte(h))
	}

	return base64.StdEncoding.EncodeToString(raw)
}

// validate rejects a create/update with missing required fields. dataLocation is
// required: on create the client sends it; on update the merge carries the
// immutable stored value forward.
func validate(sub, rg, name string, in *driver.Input) error {
	switch {
	case sub == "":
		return cerrors.New(cerrors.InvalidArgument, "subscription is required")
	case rg == "":
		return cerrors.New(cerrors.InvalidArgument, "resource group is required")
	case name == "":
		return cerrors.New(cerrors.InvalidArgument, "communicationServices name is required")
	case in.DataLocation == "":
		return cerrors.New(cerrors.InvalidArgument, "dataLocation is required")
	default:
		return nil
	}
}

// clone deep-copies a stored resource so callers never alias the backing store.
func clone(s *driver.Communication) driver.Communication {
	out := *s
	out.Tags = maps.Clone(s.Tags)
	out.LinkedDomains = slices.Clone(s.LinkedDomains)

	if s.Identity != nil {
		id := *s.Identity
		id.UserAssigned = maps.Clone(s.Identity.UserAssigned)
		out.Identity = &id
	}

	return out
}
