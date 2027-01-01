package acr

import (
	"context"
	"fmt"
	"hash/fnv"
	"sort"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	defaultRegistrySKU  = "Standard"
	classicSKU          = "Classic"
	registryProvisioned = "Succeeded"
	// emulatorTenantID is the single Azure AD directory all emulated resources
	// belong to.
	emulatorTenantID = "11111111-1111-1111-1111-111111111111"
	identityNone     = "None"
)

// Compile-time checks that Mock satisfies the Azure-specific optional surfaces.
var (
	_ driver.AzureRegistryManager  = (*Mock)(nil)
	_ driver.AzureRepositoryWriter = (*Mock)(nil)
)

// registryData is the stored ARM registry plus its admin credential pair.
type registryData struct {
	reg       driver.AzureRegistry
	password  string
	password2 string
}

func registryStoreKey(rg, name string) string {
	return rg + "/" + name
}

func subResourceKey(rg, registry, name string) string {
	return rg + "/" + registry + "/" + name
}

// CreateOrUpdateRegistry creates or replaces an ACR registry (ARM PUT). It
// reports whether the registry was newly created (vs. replaced) so the wire
// layer can distinguish 201 Created from 200 OK.
//
//nolint:gocritic // cfg mirrors the driver interface's value-type config; pointer would invite caller mutation.
func (m *Mock) CreateOrUpdateRegistry(
	_ context.Context, rg, name string, cfg driver.AzureRegistryConfig,
) (*driver.AzureRegistry, bool, error) {
	if name == "" {
		return nil, false, errors.New(errors.InvalidArgument, "registry name is required")
	}

	if rg == "" {
		return nil, false, errors.New(errors.InvalidArgument, "resource group is required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	key := registryStoreKey(rg, name)
	now := m.opts.Clock.Now().UTC()

	stored, existing := m.registries.Get(key)

	rd := stored.Clone()
	if !existing {
		rd = &registryData{
			password:  synthCredential("password/" + rg + "/" + name),
			password2: synthCredential("password2/" + rg + "/" + name),
		}
		rd.reg.CreationDate = now
		rd.reg.Subscription = cfg.Subscription
	}

	sku := defaultIfEmpty(cfg.SKUName, defaultRegistrySKU)

	rd.reg.Name = name
	rd.reg.ResourceGroup = rg
	rd.reg.Location = cfg.Location
	rd.reg.SKUName = sku
	rd.reg.SKUTier = skuTier(sku)
	rd.reg.LoginServer = strings.ToLower(name) + ".azurecr.io"
	rd.reg.AdminUserEnabled = cfg.AdminUserEnabled
	rd.reg.ProvisioningState = registryProvisioned
	rd.reg.Tags = copyTags(cfg.Tags)
	applyIdentity(&rd.reg, cfg.IdentityType, cfg.UserAssignedIdentities, rg, name)

	m.registries.Set(key, rd)

	return rd.reg.Clone(), !existing, nil
}

// UpdateRegistry applies a partial update to an existing ACR registry (ARM
// PATCH). Only fields present in upd are overwritten; everything else is
// preserved. A missing registry is a NotFound.
func (m *Mock) UpdateRegistry(
	_ context.Context, rg, name string, upd driver.AzureRegistryUpdate,
) (*driver.AzureRegistry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := registryStoreKey(rg, name)

	stored, ok := m.registries.Get(key)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "registry %q not found in resource group %q", name, rg)
	}

	rd := stored.Clone()

	if upd.Tags != nil {
		rd.reg.Tags = copyTags(upd.Tags)
	}

	if upd.SKUName != nil {
		sku := defaultIfEmpty(*upd.SKUName, defaultRegistrySKU)
		rd.reg.SKUName = sku
		rd.reg.SKUTier = skuTier(sku)
	}

	if upd.AdminUserEnabled != nil {
		rd.reg.AdminUserEnabled = *upd.AdminUserEnabled
	}

	if upd.IdentityType != nil {
		applyIdentity(&rd.reg, *upd.IdentityType, upd.UserAssignedIdentities, rg, name)
	}

	m.registries.Set(key, rd)

	return rd.reg.Clone(), nil
}

// applyIdentity echoes the submitted managed-identity block, generating a
// deterministic principal/tenant pair for a system-assigned identity and a
// synthesized principal/client pair per user-assigned identity.
func applyIdentity(reg *driver.AzureRegistry, identityType string, userAssigned []string, rg, name string) {
	reg.IdentityType = identityType
	reg.PrincipalID = ""
	reg.TenantID = ""
	reg.UserAssignedIdentities = nil

	if identityType == "" || identityType == identityNone {
		return
	}

	if strings.Contains(identityType, "SystemAssigned") {
		reg.PrincipalID = idgen.SyntheticGUID("principal/registry/" + rg + "/" + name)
		reg.TenantID = emulatorTenantID
	}

	if strings.Contains(identityType, "UserAssigned") {
		reg.UserAssignedIdentities = synthUserAssigned(userAssigned)
	}
}

// synthUserAssigned builds the deterministic principal/client pair Azure returns
// for each attached user-assigned identity resource ID.
func synthUserAssigned(ids []string) map[string]driver.AzureUserAssignedIdentity {
	if len(ids) == 0 {
		return nil
	}

	out := make(map[string]driver.AzureUserAssignedIdentity, len(ids))
	for _, id := range ids {
		out[id] = driver.AzureUserAssignedIdentity{
			PrincipalID: idgen.SyntheticGUID("uai-principal/" + id),
			ClientID:    idgen.SyntheticGUID("uai-client/" + id),
		}
	}

	return out
}

func defaultIfEmpty(v, def string) string {
	if v == "" {
		return def
	}

	return v
}

func skuTier(sku string) string {
	if sku == classicSKU {
		return classicSKU
	}

	return sku
}

// GetRegistry returns a registry by name within a resource group.
func (m *Mock) GetRegistry(_ context.Context, rg, name string) (*driver.AzureRegistry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	rd, ok := m.registries.Get(registryStoreKey(rg, name))
	if !ok {
		return nil, errors.Newf(errors.NotFound, "registry %q not found in resource group %q", name, rg)
	}

	return rd.reg.Clone(), nil
}

// DeleteRegistry removes a registry and its webhooks/replications.
func (m *Mock) DeleteRegistry(ctx context.Context, rg, name string) (err error) {
	defer m.Extensions().Deleted(ctx, &err, "", rg, "Microsoft.ContainerRegistry/registries", name)

	m.mu.Lock()
	defer m.mu.Unlock()

	return m.deleteRegistryLocked(rg, name)
}

// Purge deletes every registry, with its webhooks and
// replications, in the resource group. It backs the ARM resource-group delete
// cascade. A registry matches on its subscription and resource group,
// case-insensitively, so a same-named group in another subscription keeps its
// registries.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for _, rd := range m.registries.All() {
		at := scope.Scope{Subscription: rd.reg.Subscription, ResourceGroup: rd.reg.ResourceGroup}
		if at.InResourceGroup(in.Subscription, in.ResourceGroup) {
			_ = m.deleteRegistryLocked(rd.reg.ResourceGroup, rd.reg.Name)
		}
	}

	return nil
}

// deleteRegistryLocked removes a registry and its webhooks and replications.
// The caller holds m.mu.
func (m *Mock) deleteRegistryLocked(rg, name string) error {
	if !m.registries.Delete(registryStoreKey(rg, name)) {
		return errors.Newf(errors.NotFound, "registry %q not found in resource group %q", name, rg)
	}

	prefix := rg + "/" + name + "/"
	for _, k := range m.webhooks.Keys() {
		if strings.HasPrefix(k, prefix) {
			m.webhooks.Delete(k)
		}
	}

	for _, k := range m.replications.Keys() {
		if strings.HasPrefix(k, prefix) {
			m.replications.Delete(k)
		}
	}

	return nil
}

// ListRegistries returns registries in a resource group, or across the whole
// subscription when rg is empty, sorted by name for a stable, deterministic
// list order across calls (map iteration order is otherwise randomized).
func (m *Mock) ListRegistries(_ context.Context, rg string) ([]driver.AzureRegistry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	all := m.registries.All()
	out := make([]driver.AzureRegistry, 0, len(all))

	for _, rd := range all {
		if rg != "" && !strings.EqualFold(rd.reg.ResourceGroup, rg) {
			continue
		}

		out = append(out, *rd.reg.Clone())
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out, nil
}

// ListRegistryCredentials returns the admin username / password pair.
func (m *Mock) ListRegistryCredentials(_ context.Context, rg, name string) (*driver.AzureRegistryCredentials, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	rd, ok := m.registries.Get(registryStoreKey(rg, name))
	if !ok {
		return nil, errors.Newf(errors.NotFound, "registry %q not found in resource group %q", name, rg)
	}

	if !rd.reg.AdminUserEnabled {
		return nil, errors.Newf(
			errors.FailedPrecondition, "admin user is not enabled for registry %q", name,
		)
	}

	return &driver.AzureRegistryCredentials{
		Username:  name,
		Password:  rd.password,
		Password2: rd.password2,
	}, nil
}

// RegenerateRegistryCredential rotates the named password (password / password2).
func (m *Mock) RegenerateRegistryCredential(
	_ context.Context, rg, name, passwordName string,
) (*driver.AzureRegistryCredentials, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	rd, ok := m.registries.Get(registryStoreKey(rg, name))
	if !ok {
		return nil, errors.Newf(errors.NotFound, "registry %q not found in resource group %q", name, rg)
	}

	if !rd.reg.AdminUserEnabled {
		return nil, errors.Newf(
			errors.FailedPrecondition, "admin user is not enabled for registry %q", name,
		)
	}

	seed := fmt.Sprintf("%s/%s/%d", rg, name, m.opts.Clock.Now().UnixNano())
	updated := rd.Clone()

	switch passwordName {
	case "password":
		updated.password = synthCredential("password/regen/" + seed)
	case "password2":
		updated.password2 = synthCredential("password2/regen/" + seed)
	default:
		return nil, errors.Newf(errors.InvalidArgument, "invalid password name %q", passwordName)
	}

	m.registries.Set(registryStoreKey(rg, name), updated)

	return &driver.AzureRegistryCredentials{
		Username:  name,
		Password:  updated.password,
		Password2: updated.password2,
	}, nil
}

// ListRegistryUsages returns the registry's quota usages, using the included
// storage and webhook-count limits for the registry's actual SKU tier (see
// https://learn.microsoft.com/azure/container-registry/container-registry-skus):
// Basic 10 GiB / 2 webhooks, Standard 100 GiB / 10 webhooks, Premium 500 GiB /
// 500 webhooks.
func (m *Mock) ListRegistryUsages(_ context.Context, rg, name string) ([]driver.AzureRegistryUsage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	rd, ok := m.registries.Get(registryStoreKey(rg, name))
	if !ok {
		return nil, errors.Newf(errors.NotFound, "registry %q not found in resource group %q", name, rg)
	}

	storageLimit, webhookLimit := skuUsageLimits(rd.reg.SKUName)

	return []driver.AzureRegistryUsage{
		{Name: "Size", Limit: storageLimit, CurrentValue: 0, Unit: "Bytes"},
		{Name: "Webhooks", Limit: webhookLimit, CurrentValue: int64(m.countSubResources(m.webhooks.Keys(), rg, name)), Unit: "Count"},
	}, nil
}

const (
	gibBytes = 1 << 30

	basicStorageLimitGiB    = 10
	standardStorageLimitGiB = 100
	premiumStorageLimitGiB  = 500

	basicWebhookLimit    = 2
	standardWebhookLimit = 10
	premiumWebhookLimit  = 500
)

// skuUsageLimits returns the included storage (bytes) and webhook-count
// limits for a registry's SKU. An unrecognized SKU falls back to Standard's
// limits, matching defaultRegistrySKU.
func skuUsageLimits(sku string) (storageBytes, webhookLimit int64) {
	switch sku {
	case "Basic":
		return basicStorageLimitGiB * gibBytes, basicWebhookLimit
	case "Premium":
		return premiumStorageLimitGiB * gibBytes, premiumWebhookLimit
	default:
		return standardStorageLimitGiB * gibBytes, standardWebhookLimit
	}
}

func (*Mock) countSubResources(keys []string, rg, registry string) int {
	prefix := rg + "/" + registry + "/"
	n := 0

	for _, k := range keys {
		if strings.HasPrefix(k, prefix) {
			n++
		}
	}

	return n
}

// synthCredential derives a deterministic base64-ish password from a seed.
func synthCredential(seed string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(seed))

	return fmt.Sprintf("%016x%016x", h.Sum64(), fnvSalted(seed))
}

func fnvSalted(seed string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(seed + "#cred"))

	return h.Sum64()
}

// CreateOrUpdateWebhook creates or replaces a registry webhook (ARM PUT). It
// reports whether the webhook was newly created so the wire layer can return
// 201 Created vs 200 OK.
//
//nolint:gocritic // cfg mirrors the driver interface's value-type config; pointer would invite caller mutation.
func (m *Mock) CreateOrUpdateWebhook(
	_ context.Context, rg, registry, name string, cfg driver.AzureWebhookConfig,
) (*driver.AzureWebhook, bool, error) {
	if name == "" {
		return nil, false, errors.New(errors.InvalidArgument, "webhook name is required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.registries.Has(registryStoreKey(rg, registry)) {
		return nil, false, errors.Newf(errors.NotFound, "registry %q not found in resource group %q", registry, rg)
	}

	key := subResourceKey(rg, registry, name)
	_, existing := m.webhooks.Get(key)

	wh := &driver.AzureWebhook{
		Name:              name,
		RegistryName:      registry,
		ResourceGroup:     rg,
		Location:          cfg.Location,
		Tags:              copyTags(cfg.Tags),
		ServiceURI:        cfg.ServiceURI,
		Actions:           append([]string(nil), cfg.Actions...),
		Scope:             cfg.Scope,
		Status:            defaultIfEmpty(cfg.Status, "enabled"),
		CustomHeaders:     copyTags(cfg.CustomHeaders),
		ProvisioningState: registryProvisioned,
	}

	m.webhooks.Set(key, wh)

	return wh.Clone(), !existing, nil
}

// UpdateWebhook applies a partial update to an existing registry webhook (ARM
// PATCH). Only fields present in upd are overwritten. A missing webhook is a
// NotFound.
func (m *Mock) UpdateWebhook(
	_ context.Context, rg, registry, name string, upd driver.AzureWebhookUpdate,
) (*driver.AzureWebhook, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := subResourceKey(rg, registry, name)

	stored, ok := m.webhooks.Get(key)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "webhook %q not found on registry %q", name, registry)
	}

	wh := stored.Clone()

	if upd.Tags != nil {
		wh.Tags = copyTags(upd.Tags)
	}

	if upd.ServiceURI != nil {
		wh.ServiceURI = *upd.ServiceURI
	}

	if upd.Actions != nil {
		wh.Actions = append([]string(nil), upd.Actions...)
	}

	if upd.Scope != nil {
		wh.Scope = *upd.Scope
	}

	if upd.Status != nil {
		wh.Status = *upd.Status
	}

	if upd.CustomHeaders != nil {
		wh.CustomHeaders = copyTags(upd.CustomHeaders)
	}

	m.webhooks.Set(key, wh)

	return wh.Clone(), nil
}

// GetWebhook returns a webhook by name.
func (m *Mock) GetWebhook(_ context.Context, rg, registry, name string) (*driver.AzureWebhook, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	wh, ok := m.webhooks.Get(subResourceKey(rg, registry, name))
	if !ok {
		return nil, errors.Newf(errors.NotFound, "webhook %q not found on registry %q", name, registry)
	}

	return wh.Clone(), nil
}

// DeleteWebhook removes a webhook.
func (m *Mock) DeleteWebhook(ctx context.Context, rg, registry, name string) (err error) {
	defer m.Extensions().Deleted(ctx, &err, "", rg, "Microsoft.ContainerRegistry/registries/webhooks", registry, name)

	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.webhooks.Delete(subResourceKey(rg, registry, name)) {
		return errors.Newf(errors.NotFound, "webhook %q not found on registry %q", name, registry)
	}

	return nil
}

// ListWebhooks returns all webhooks on a registry, sorted by name for a
// stable, deterministic list order across calls.
//
//nolint:dupl // webhook and replication sub-resource lists are intentionally typed; sharing via generics adds noise.
func (m *Mock) ListWebhooks(_ context.Context, rg, registry string) ([]driver.AzureWebhook, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.registries.Has(registryStoreKey(rg, registry)) {
		return nil, errors.Newf(errors.NotFound, "registry %q not found in resource group %q", registry, rg)
	}

	prefix := rg + "/" + registry + "/"
	all := m.webhooks.All()
	out := make([]driver.AzureWebhook, 0)

	for k, wh := range all {
		if strings.HasPrefix(k, prefix) {
			out = append(out, *wh.Clone())
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out, nil
}

// CreateOrUpdateReplication creates or replaces a geo-replication (ARM PUT). It
// reports whether the replication was newly created so the wire layer can
// return 201 Created vs 200 OK.
func (m *Mock) CreateOrUpdateReplication(
	_ context.Context, rg, registry, name string, cfg driver.AzureReplicationConfig,
) (*driver.AzureReplication, bool, error) {
	if name == "" {
		return nil, false, errors.New(errors.InvalidArgument, "replication name is required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.registries.Has(registryStoreKey(rg, registry)) {
		return nil, false, errors.Newf(errors.NotFound, "registry %q not found in resource group %q", registry, rg)
	}

	key := subResourceKey(rg, registry, name)
	_, existing := m.replications.Get(key)

	rep := &driver.AzureReplication{
		Name:                  name,
		RegistryName:          registry,
		ResourceGroup:         rg,
		Location:              cfg.Location,
		Tags:                  copyTags(cfg.Tags),
		RegionEndpointEnabled: cfg.RegionEndpointEnabled,
		ProvisioningState:     registryProvisioned,
		Status:                "Ready",
	}

	m.replications.Set(key, rep)

	return rep.Clone(), !existing, nil
}

// UpdateReplication applies a partial update to an existing geo-replication
// (ARM PATCH). Only fields present in upd are overwritten. A missing
// replication is a NotFound.
func (m *Mock) UpdateReplication(
	_ context.Context, rg, registry, name string, upd driver.AzureReplicationUpdate,
) (*driver.AzureReplication, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := subResourceKey(rg, registry, name)

	stored, ok := m.replications.Get(key)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "replication %q not found on registry %q", name, registry)
	}

	rep := stored.Clone()

	if upd.Tags != nil {
		rep.Tags = copyTags(upd.Tags)
	}

	if upd.RegionEndpointEnabled != nil {
		rep.RegionEndpointEnabled = *upd.RegionEndpointEnabled
	}

	m.replications.Set(key, rep)

	return rep.Clone(), nil
}

// GetReplication returns a replication by name.
func (m *Mock) GetReplication(_ context.Context, rg, registry, name string) (*driver.AzureReplication, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	rep, ok := m.replications.Get(subResourceKey(rg, registry, name))
	if !ok {
		return nil, errors.Newf(errors.NotFound, "replication %q not found on registry %q", name, registry)
	}

	return rep.Clone(), nil
}

// DeleteReplication removes a replication.
func (m *Mock) DeleteReplication(ctx context.Context, rg, registry, name string) (err error) {
	defer m.Extensions().Deleted(ctx, &err, "", rg, "Microsoft.ContainerRegistry/registries/replications", registry, name)

	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.replications.Delete(subResourceKey(rg, registry, name)) {
		return errors.Newf(errors.NotFound, "replication %q not found on registry %q", name, registry)
	}

	return nil
}

// ListReplications returns all replications on a registry, sorted by name for
// a stable, deterministic list order across calls.
//
//nolint:dupl // webhook and replication sub-resource lists are intentionally typed; sharing via generics adds noise.
func (m *Mock) ListReplications(_ context.Context, rg, registry string) ([]driver.AzureReplication, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.registries.Has(registryStoreKey(rg, registry)) {
		return nil, errors.Newf(errors.NotFound, "registry %q not found in resource group %q", registry, rg)
	}

	prefix := rg + "/" + registry + "/"
	all := m.replications.All()
	out := make([]driver.AzureReplication, 0)

	for k, rep := range all {
		if strings.HasPrefix(k, prefix) {
			out = append(out, *rep.Clone())
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out, nil
}
