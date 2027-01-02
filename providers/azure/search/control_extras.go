package search

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/azuresearch/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	subsdriver "github.com/stackshy/cloudemu/v2/services/subscriptions/driver"
)

const (
	privateLinkGroupSearch = "searchService"
	privateLinkZoneSearch  = "privatelink.search.windows.net"
	nspDefaultAccessMode   = "Learning"
	nspStateSucceeded      = "Succeeded"
	upgradeNotAvailable    = "notAvailable"
	reasonInvalidName      = "Invalid"
	reasonAlreadyExists    = "AlreadyExists"
	searchServicesType     = "searchServices"
)

type skuQuota struct {
	name      string
	localized string
	limit     int32
}

//nolint:gochecknoglobals // immutable SKU quota catalog
var searchSKUQuotas = []skuQuota{
	{name: skuFree, localized: "Free", limit: 1},
	{name: skuBasic, localized: "Basic", limit: 16},
	{name: defaultSKU, localized: "Standard", limit: 16},
	{name: skuStandard2, localized: "Standard2", limit: 8},
	{name: skuStandard3, localized: "Standard3", limit: 6},
	{name: skuStorageL1, localized: "StorageOptimizedL1", limit: 6},
	{name: skuStorageL2, localized: "StorageOptimizedL2", limit: 6},
	{name: skuServerless, localized: "Serverless", limit: 100},
}

// ListPrivateLinkResources returns the private link resource types supported
// by an Azure AI Search service.
func (m *Mock) ListPrivateLinkResources(ctx context.Context, resourceGroup, name string) ([]driver.PrivateLinkResource, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.requireService(ctx, resourceGroup, name); err != nil {
		return nil, err
	}

	return []driver.PrivateLinkResource{{
		ID:                m.svcChildID(resourceGroup, name, "privateLinkResources/"+privateLinkGroupSearch),
		Name:              privateLinkGroupSearch,
		GroupID:           privateLinkGroupSearch,
		RequiredMembers:   []string{privateLinkGroupSearch},
		RequiredZoneNames: []string{privateLinkZoneSearch},
	}}, nil
}

// SeedNSPConfiguration stores a network security perimeter configuration on a
// search service for tests and in-process callers. It is intentionally not part
// of driver.SearchControl because Azure manages NSP associations out of band.
//
//nolint:gocritic // cfg is copied once on store
func (m *Mock) SeedNSPConfiguration(resourceGroup, name string, cfg driver.NSPConfiguration) (*driver.NSPConfiguration, error) {
	if cfg.Name == "" {
		return nil, errors.New(errors.InvalidArgument, "network security perimeter configuration name is required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.services.Get(key(resourceGroup, name)); !ok {
		return nil, errors.Newf(errors.NotFound, "search service %q not found", name)
	}

	stored := cfg
	stored.ID = m.svcChildID(resourceGroup, name, "networkSecurityPerimeterConfigurations/"+cfg.Name)

	if stored.ProvisioningState == "" {
		stored.ProvisioningState = nspStateSucceeded
	}

	if stored.AccessMode == "" {
		stored.AccessMode = nspDefaultAccessMode
	}

	m.nspConfigs.Set(key(resourceGroup, name, "nsp", cfg.Name), &stored)

	out := stored

	return &out, nil
}

// GetNSPConfiguration returns a single network security perimeter configuration.
func (m *Mock) GetNSPConfiguration(
	ctx context.Context, resourceGroup, name, configName string,
) (*driver.NSPConfiguration, error) {
	if err := m.requireService(ctx, resourceGroup, name); err != nil {
		return nil, err
	}

	cfg, ok := m.nspConfigs.Get(key(resourceGroup, name, "nsp", configName))
	if !ok {
		return nil, errors.Newf(errors.NotFound, "network security perimeter configuration %q not found", configName)
	}

	out := *cfg

	return &out, nil
}

// ListNSPConfigurations lists network security perimeter configurations on a
// search service, sorted by name.
func (m *Mock) ListNSPConfigurations(ctx context.Context, resourceGroup, name string) ([]driver.NSPConfiguration, error) {
	if err := m.requireService(ctx, resourceGroup, name); err != nil {
		return nil, err
	}

	prefix := key(resourceGroup, name, "nsp") + "/"
	out := make([]driver.NSPConfiguration, 0)

	for k, cfg := range m.nspConfigs.All() {
		if strings.HasPrefix(k, prefix) {
			out = append(out, *cfg)
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out, nil
}

// ReconcileNSPConfiguration resyncs a network security perimeter configuration
// back to the Succeeded provisioning state.
//
//cloudemu:operation arm
func (m *Mock) ReconcileNSPConfiguration(ctx context.Context, resourceGroup, name, configName string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.requireService(ctx, resourceGroup, name); err != nil {
		return err
	}

	k := key(resourceGroup, name, "nsp", configName)

	cfg, ok := m.nspConfigs.Get(k)
	if !ok {
		return errors.Newf(errors.NotFound, "network security perimeter configuration %q not found", configName)
	}

	updated := *cfg
	updated.ProvisioningState = nspStateSucceeded
	m.nspConfigs.Set(k, &updated)

	return nil
}

// UpgradeService records an upgrade of the search service to the latest version.
func (m *Mock) UpgradeService(ctx context.Context, resourceGroup, name string) (*driver.Service, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	k := key(resourceGroup, name)

	s, ok := m.service(ctx, resourceGroup, name)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "search service %q not found", name)
	}

	updated := *s
	updated.UpgradeAvailable = upgradeNotAvailable
	updated.ServiceUpgradedAt = m.now()
	updated.Status = driver.StatusRunning
	updated.ProvisioningState = driver.StateSucceeded
	m.services.Set(k, &updated)

	return cloneService(&updated), nil
}

func (m *Mock) countSKUsInLocation(ctx context.Context, location string) map[string]int32 {
	norm := subsdriver.NormalizeLocation(location)
	counts := make(map[string]int32)

	for _, s := range m.services.All() {
		if subsdriver.NormalizeLocation(s.Location) == norm && scope.Lists(ctx, s.Subscription) {
			counts[strings.ToLower(s.SKUName)]++
		}
	}

	return counts
}

func buildQuotaUsage(sub, location string, q skuQuota, used int32) driver.QuotaUsage {
	return driver.QuotaUsage{
		ID:             fmt.Sprintf("/subscriptions/%s/providers/%s/locations/%s/usages/%s", sub, searchProvider, location, q.name),
		Unit:           unitCount,
		CurrentValue:   used,
		Limit:          q.limit,
		Name:           q.name,
		LocalizedValue: q.localized,
	}
}

// ListUsagesBySubscription reports quota usage for every supported SKU in location.
func (m *Mock) ListUsagesBySubscription(ctx context.Context, location string) ([]driver.QuotaUsage, error) {
	if location == "" {
		return nil, errors.New(errors.InvalidArgument, "location is required")
	}

	sub := scope.SubscriptionOr(ctx, m.opts.AccountID)
	counts := m.countSKUsInLocation(scope.WithSubscription(ctx, sub), location)
	out := make([]driver.QuotaUsage, 0, len(searchSKUQuotas))

	for _, q := range searchSKUQuotas {
		out = append(out, buildQuotaUsage(sub, location, q, counts[q.name]))
	}

	return out, nil
}

// GetUsageBySubscriptionSKU reports quota usage for one SKU in location.
func (m *Mock) GetUsageBySubscriptionSKU(ctx context.Context, location, skuName string) (*driver.QuotaUsage, error) {
	if location == "" {
		return nil, errors.New(errors.InvalidArgument, "location is required")
	}

	if skuName == "" {
		return nil, errors.New(errors.InvalidArgument, "sku name is required")
	}

	sub := scope.SubscriptionOr(ctx, m.opts.AccountID)
	target := strings.ToLower(skuName)

	for _, q := range searchSKUQuotas {
		if q.name == target {
			counts := m.countSKUsInLocation(scope.WithSubscription(ctx, sub), location)
			out := buildQuotaUsage(sub, location, q, counts[q.name])

			return &out, nil
		}
	}

	return nil, errors.Newf(errors.NotFound, "search SKU %q not found", skuName)
}

// CheckNameAvailability validates a search service name and checks global uniqueness.
func (m *Mock) CheckNameAvailability(_ context.Context, name, resourceType string) (*driver.NameAvailability, error) {
	if !strings.EqualFold(resourceType, searchServicesType) &&
		!strings.EqualFold(resourceType, searchProvider+"/"+searchServicesType) {
		return nil, errors.Newf(errors.InvalidArgument, "unsupported resource type %q", resourceType)
	}

	if err := validateServiceName(name); err != nil {
		return &driver.NameAvailability{
			Available: false,
			Reason:    reasonInvalidName,
			Message:   errors.Message(err),
		}, nil
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	for _, s := range m.services.All() {
		if strings.EqualFold(s.Name, name) {
			return &driver.NameAvailability{
				Available: false,
				Reason:    reasonAlreadyExists,
			}, nil
		}
	}

	return &driver.NameAvailability{Available: true}, nil
}
