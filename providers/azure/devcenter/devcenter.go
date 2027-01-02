// Package devcenter provides an in-memory mock of Azure Dev Center
// (Microsoft.DevCenter/devcenters), the ARM control plane only. It manages the
// dev center resource lifecycle (create/update/get/delete/list); the data plane
// (the devcenter.azure.com developer API: projects, pools, catalogs, dev boxes,
// environments) is out of scope.
//
// The resource carries a set of computed, service-minted fields that MUST stay
// stable for the lifetime of the resource so infrastructure-as-code tools
// (Terraform's azurerm_dev_center) see no drift on re-plan:
//   - devCenterUri: "https://<guid>-<name>.<region>.devcenter.azure.com",
//     deterministic from the name and region.
//   - provisioningState: "Succeeded" once provisioning completes.
//   - identity.principalId / identity.tenantId for a system-assigned identity.
//
// Every computed field is derived deterministically from the resource identity,
// so the same resource always reports the same values, across gets, patches and
// a snapshot/restore.
package devcenter

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/devcenter/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	subsdriver "github.com/stackshy/cloudemu/v2/services/subscriptions/driver"
)

const (
	// stateSucceeded is the terminal provisioning state a synchronous ARM PUT
	// reaches immediately.
	stateSucceeded = "Succeeded"
	// uriSuffix is the fixed tail of every dev center URI host; real Azure emits
	// "https://<guid>-<name>.<region>.devcenter.azure.com".
	uriSuffix = "devcenter.azure.com"
	// enabled / disabled are the ARM enum values for the catalog-item-sync toggle.
	enabled  = "Enabled"
	disabled = "Disabled"
)

var devCenterName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]{2,25}$`)

// Mock is the in-memory backend for dev center resources.
type Mock struct {
	containers.Reporter

	mu    sync.RWMutex
	store *memstore.Store[*driver.DevCenter]

	// tenantID is the single AAD tenant this estate belongs to; every
	// system-assigned identity reports it. Deterministic, so it survives a
	// restart without being persisted.
	tenantID string

	writes *memstore.Counter // of the whole state, for Generation
}

// New creates an empty dev center mock.
func New(_ *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:   writes,
		store:    memstore.New[*driver.DevCenter](counted),
		tenantID: idgen.SyntheticGUID("cloudemu/azure/tenant"),
	}
}

// key is the case-insensitive store key for a resource.
func key(sub, rg, name string) string {
	return strings.ToLower(idgen.AzureID(sub, rg, driver.ProviderNamespace, driver.ResourceType, name))
}

// CreateOrUpdate creates a new dev center or updates an existing one. The
// computed fields (devCenterUri, identity ids) are minted deterministically so
// they stay stable across updates. Location is immutable and preserved on
// update. It returns the stored resource and whether it was newly created.
func (m *Mock) CreateOrUpdate(_ context.Context, sub, rg, name, location string, in *driver.Input) (driver.DevCenter, bool, error) {
	if err := validate(sub, rg, name); err != nil {
		return driver.DevCenter{}, false, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	k := key(sub, rg, name)

	existing, existed := m.store.Get(k)
	created := !existed

	var s driver.DevCenter
	if existed {
		if location != "" && subsdriver.NormalizeLocation(existing.Location) != subsdriver.NormalizeLocation(location) {
			return driver.DevCenter{}, false, cerrors.NewReason(cerrors.InvalidArgument, "InvalidResourceLocation",
				"dev center location cannot be changed")
		}
		s = *existing
	} else {
		if strings.TrimSpace(location) == "" {
			return driver.DevCenter{}, false, cerrors.New(cerrors.InvalidArgument, "dev center location is required")
		}
		s = newDevCenter(sub, rg, name, location)
	}

	applyInput(&s, in)

	// Identity is re-resolved only when the request supplies one; a PATCH that
	// omits identity preserves the stored value (an explicit "None" clears it).
	if in.Identity != nil {
		s.Identity = m.resolveIdentity(in.Identity, sub, rg, name)
	}

	mintComputed(&s)

	m.store.Set(k, &s)

	return clone(&s), created, nil
}

// newDevCenter seeds a fresh resource with its immutable identity, location and
// the ARM default toggle value.
func newDevCenter(sub, rg, name, location string) driver.DevCenter {
	return driver.DevCenter{
		Subscription:                sub,
		ResourceGroup:               rg,
		Name:                        name,
		Location:                    location,
		CatalogItemSyncEnableStatus: disabled,
		ProvisioningState:           stateSucceeded,
	}
}

// Get returns the resource, or a NotFound error.
func (m *Mock) Get(_ context.Context, sub, rg, name string) (driver.DevCenter, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	s, ok := m.store.Get(key(sub, rg, name))
	if !ok {
		return driver.DevCenter{}, cerrors.Newf(cerrors.NotFound, "dev center %q not found", name)
	}

	return clone(s), nil
}

// Delete removes the resource, reporting whether it existed.
//
//cloudemu:operation arm
func (m *Mock) Delete(ctx context.Context, sub, rg, name string) (_ bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, sub, rg, "Microsoft.DevCenter/devcenters", name)

	m.mu.Lock()
	defer m.mu.Unlock()

	return m.store.Delete(key(sub, rg, name)), nil
}

// ListByResourceGroup returns every resource in the group, sorted by name.
func (m *Mock) ListByResourceGroup(_ context.Context, sub, rg string) ([]driver.DevCenter, error) {
	return m.filter(func(s *driver.DevCenter) bool {
		return strings.EqualFold(s.Subscription, sub) && strings.EqualFold(s.ResourceGroup, rg)
	}), nil
}

// ListBySubscription returns every resource in the subscription, sorted by name.
func (m *Mock) ListBySubscription(_ context.Context, sub string) ([]driver.DevCenter, error) {
	return m.filter(func(s *driver.DevCenter) bool {
		return strings.EqualFold(s.Subscription, sub)
	}), nil
}

// DiscoverDevCenters returns every stored resource, for the inventory walk.
func (m *Mock) DiscoverDevCenters(_ context.Context) ([]driver.DevCenter, error) {
	return m.filter(func(*driver.DevCenter) bool { return true }), nil
}

// Purge deletes every dev center under sub/rg, so a resource-group
// delete cascades into its dev centers.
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
func (m *Mock) filter(pred func(*driver.DevCenter) bool) []driver.DevCenter {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var out []driver.DevCenter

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
func applyInput(s *driver.DevCenter, in *driver.Input) {
	if in.Tags != nil {
		s.Tags = maps.Clone(in.Tags)
	}

	if in.DisplayName != nil {
		s.DisplayName = *in.DisplayName
	}

	if in.CatalogItemSyncEnableStatus != nil && *in.CatalogItemSyncEnableStatus != "" {
		s.CatalogItemSyncEnableStatus = normalizeEnum(*in.CatalogItemSyncEnableStatus)
	}
}

// mintComputed fills the stable, service-minted fields. Every value is derived
// deterministically from the stored identity, so it never changes on a read.
func mintComputed(s *driver.DevCenter) {
	s.ProvisioningState = stateSucceeded
	s.DevCenterURI = uriFor(s.Name, s.Location)
}

// uriFor builds the deterministic dev center URI, matching the real
// "https://<guid>-<name>.<region>.devcenter.azure.com" shape.
func uriFor(name, location string) string {
	guid := idgen.SyntheticGUID("devcenter-uri/" + strings.ToLower(name))

	return fmt.Sprintf("https://%s-%s.%s.%s", guid, strings.ToLower(name), regionCode(location), uriSuffix)
}

// regionCode normalizes an ARM location into the host label real Azure uses in
// the URI (lowercased, whitespace removed). The exact value only has to be
// stable: Terraform reads the URI back verbatim.
func regionCode(location string) string {
	if location == "" {
		return "global"
	}

	return strings.ToLower(strings.ReplaceAll(location, " ", ""))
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

// validate checks the resource identity for a create or update.
func validate(sub, rg, name string) error {
	switch {
	case sub == "":
		return cerrors.New(cerrors.InvalidArgument, "subscription is required")
	case rg == "":
		return cerrors.New(cerrors.InvalidArgument, "resource group is required")
	case !devCenterName.MatchString(name):
		return cerrors.New(cerrors.InvalidArgument,
			"dev center name must be 3 to 26 letters, digits, or hyphens, and start with a letter or digit")
	default:
		return nil
	}
}

// clone deep-copies a stored resource so callers never alias the backing store.
func clone(s *driver.DevCenter) driver.DevCenter {
	out := *s
	out.Tags = maps.Clone(s.Tags)

	if s.Identity != nil {
		id := *s.Identity
		id.UserAssigned = maps.Clone(s.Identity.UserAssigned)
		out.Identity = &id
	}

	return out
}
