package vnet

import (
	"cmp"
	"context"
	"crypto/sha256"
	"fmt"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Compile-time check that Mock serves the Azure Private Link surface.
var _ driver.AzurePrivateLink = (*Mock)(nil)

// privateLinkKey composes the store key from the ARM addressing pair, matching
// gatewayKey: resource-group names are case-insensitive in Azure, so the group
// is lower-cased while the resource name is preserved as-is.
func privateLinkKey(sub, resourceGroup, name string) string {
	return scope.ARMKey(sub, groupKey(resourceGroup, name))
}

// Private endpoints.

// PutAzurePrivateEndpoint creates or replaces a private endpoint in place, keyed
// by (resourceGroup, name), so a repeat createOrUpdate PUT updates rather than
// duplicating. A new connection or subnet moves the records its DNS zone
// groups wrote.
//
//cloudemu:operation arm
//nolint:gocritic // hugeParam: pe mirrors the AzurePrivateLink driver signature.
func (m *Mock) PutAzurePrivateEndpoint(ctx context.Context, pe driver.AzurePrivateEndpoint) driver.AzurePrivateEndpoint {
	stored := clonePrivateEndpoint(pe)
	stored.Subscription = cmp.Or(pe.Subscription, m.subOf(ctx, m.azurePrivateEndpoints, groupKey(pe.ResourceGroup, pe.Name)))
	key := privateLinkKey(stored.Subscription, pe.ResourceGroup, pe.Name)
	stored.DNSZoneGroups = nil

	m.peMu.Lock()

	prev, existed := m.azurePrivateEndpoints.Get(key)
	if existed {
		stored.DNSZoneGroups = cloneDNSZoneGroups(prev.DNSZoneGroups)
	}

	m.azurePrivateEndpoints.Set(key, stored)
	m.peMu.Unlock()

	if existed {
		m.moveEndpointRecords(ctx, key, &prev, &stored)
	}

	return clonePrivateEndpoint(stored)
}

// GetAzurePrivateEndpoint returns the endpoint identified by (resourceGroup, name).
func (m *Mock) GetAzurePrivateEndpoint(
	ctx context.Context, resourceGroup, name string,
) (driver.AzurePrivateEndpoint, bool) {
	sub := m.subOf(ctx, m.azurePrivateEndpoints, groupKey(resourceGroup, name))
	pe, ok := m.azurePrivateEndpoints.Get(privateLinkKey(sub, resourceGroup, name))
	if !ok {
		return driver.AzurePrivateEndpoint{}, false
	}

	return clonePrivateEndpoint(pe), true
}

// FindAzurePrivateEndpoint returns the endpoint identified by (resourceGroup, name) or NotFound.
//
//cloudemu:name GetAzurePrivateEndpoint
func (m *Mock) FindAzurePrivateEndpoint(
	ctx context.Context, resourceGroup, name string,
) (driver.AzurePrivateEndpoint, error) {
	v, ok := m.GetAzurePrivateEndpoint(ctx, resourceGroup, name)

	return v, foundNamed(ok, "private endpoint", name)
}

// DeleteAzurePrivateEndpoint removes the endpoint and the records its DNS zone
// groups wrote, reporting whether it existed.
//
//cloudemu:operation arm
func (m *Mock) DeleteAzurePrivateEndpoint(ctx context.Context, resourceGroup, name string) bool {
	sub := m.subOf(ctx, m.azurePrivateEndpoints, groupKey(resourceGroup, name))
	defer m.Extensions().Deleted(ctx, nil, sub, resourceGroup, "Microsoft.Network/privateEndpoints", name)

	// Serialized with the endpoint's other writers so a concurrent DNS zone
	// group put cannot write a deleted endpoint back.
	key := privateLinkKey(sub, resourceGroup, name)

	m.peMu.Lock()
	pe, _ := m.azurePrivateEndpoints.Get(key)
	existed := m.azurePrivateEndpoints.Delete(key)
	m.peMu.Unlock()

	if existed {
		// The endpoint is gone whatever happens to its records.
		_ = m.settleRecords(ctx, key, m.recordsOf(&pe, endpointRecordName(&pe), pe.DNSZoneGroups))
	}

	return existed
}

// ListAzurePrivateEndpoints returns the endpoints in a resource group, or all
// when resourceGroup is empty (subscription-wide list), ordered by key.
func (m *Mock) ListAzurePrivateEndpoints(ctx context.Context, resourceGroup string) []driver.AzurePrivateEndpoint {
	out := make([]driver.AzurePrivateEndpoint, 0)

	values := m.azurePrivateEndpoints.SortedValues()
	for i := range values {
		if resourceGroup != "" && !strings.EqualFold(values[i].ResourceGroup, resourceGroup) || !scope.Lists(ctx, values[i].Subscription) {
			continue
		}

		out = append(out, clonePrivateEndpoint(values[i]))
	}

	return out
}

// Private link services.

// PutAzurePrivateLinkService creates or replaces a private link service in place.
//
//cloudemu:operation arm
//nolint:gocritic // hugeParam: pls mirrors the AzurePrivateLink driver signature.
func (m *Mock) PutAzurePrivateLinkService(ctx context.Context, pls driver.AzurePrivateLinkService) driver.AzurePrivateLinkService {
	// The alias is made from the subscription, so that is set first.
	pls.Subscription = cmp.Or(pls.Subscription, m.subOf(ctx, m.azurePrivateLinkServices, groupKey(pls.ResourceGroup, pls.Name)))
	stored := clonePrivateLinkService(pls)
	m.azurePrivateLinkServices.Set(privateLinkKey(stored.Subscription, pls.ResourceGroup, pls.Name), stored)

	return clonePrivateLinkService(stored)
}

// GetAzurePrivateLinkService returns the service identified by (resourceGroup, name).
func (m *Mock) GetAzurePrivateLinkService(
	ctx context.Context, resourceGroup, name string,
) (driver.AzurePrivateLinkService, bool) {
	sub := m.subOf(ctx, m.azurePrivateLinkServices, groupKey(resourceGroup, name))
	pls, ok := m.azurePrivateLinkServices.Get(privateLinkKey(sub, resourceGroup, name))
	if !ok {
		return driver.AzurePrivateLinkService{}, false
	}

	return clonePrivateLinkService(pls), true
}

// FindAzurePrivateLinkService returns the service identified by (resourceGroup, name) or NotFound.
//
//cloudemu:name GetAzurePrivateLinkService
func (m *Mock) FindAzurePrivateLinkService(
	ctx context.Context, resourceGroup, name string,
) (driver.AzurePrivateLinkService, error) {
	v, ok := m.GetAzurePrivateLinkService(ctx, resourceGroup, name)

	return v, foundNamed(ok, "private link service", name)
}

// DeleteAzurePrivateLinkService removes the service, reporting whether it existed.
//
//cloudemu:operation arm
func (m *Mock) DeleteAzurePrivateLinkService(ctx context.Context, resourceGroup, name string) bool {
	sub := m.subOf(ctx, m.azurePrivateLinkServices, groupKey(resourceGroup, name))
	defer m.Extensions().Deleted(ctx, nil, sub, resourceGroup, "Microsoft.Network/privateLinkServices", name)

	return m.azurePrivateLinkServices.Delete(privateLinkKey(sub, resourceGroup, name))
}

// ListAzurePrivateLinkServices returns the services in a resource group, or all
// when resourceGroup is empty (subscription-wide list), ordered by key.
func (m *Mock) ListAzurePrivateLinkServices(ctx context.Context, resourceGroup string) []driver.AzurePrivateLinkService {
	out := make([]driver.AzurePrivateLinkService, 0)

	values := m.azurePrivateLinkServices.SortedValues()
	for i := range values {
		if resourceGroup != "" && !strings.EqualFold(values[i].ResourceGroup, resourceGroup) || !scope.Lists(ctx, values[i].Subscription) {
			continue
		}

		out = append(out, clonePrivateLinkService(values[i]))
	}

	return out
}

// Clone helpers deep-copy the tag map and any slices so stored and returned
// values never alias a caller's containers.

//nolint:gocritic // hugeParam: pe mirrors the AzurePrivateLink driver signature.
func clonePrivateEndpoint(pe driver.AzurePrivateEndpoint) driver.AzurePrivateEndpoint {
	out := pe
	out.Location = cmp.Or(out.Location, defaultLocation)
	out.Tags = maybeCopyTags(pe.Tags)
	out.PrivateLinkServiceConnections = cloneConnections(pe.PrivateLinkServiceConnections)
	out.ManualConnections = cloneConnections(pe.ManualConnections)
	out.DNSZoneGroups = cloneDNSZoneGroups(pe.DNSZoneGroups)

	return out
}

func cloneConnections(in []driver.AzurePrivateLinkServiceConnection) []driver.AzurePrivateLinkServiceConnection {
	if len(in) == 0 {
		return nil
	}

	out := make([]driver.AzurePrivateLinkServiceConnection, len(in))
	for i := range in {
		out[i] = in[i]

		if len(in[i].GroupIDs) > 0 {
			out[i].GroupIDs = append([]string(nil), in[i].GroupIDs...)
		}
	}

	return out
}

// privateLinkServiceAlias synthesizes Azure's {name}.{GUID}.{region}.azure.privatelinkservice
// alias deterministically from the service's (resourceGroup, name) pair so every read
// returns the same alias, including for services loaded from older state files.
func privateLinkServiceAlias(sub, resourceGroup, name, location string) string {
	h := sha256.Sum256([]byte(privateLinkKey(sub, resourceGroup, name)))
	guid := fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", h[0:4], h[4:6], h[6:8], h[8:10], h[10:16])

	return name + "." + guid + "." + location + ".azure.privatelinkservice"
}

//nolint:gocritic // hugeParam: pls mirrors the AzurePrivateLink driver signature.
func clonePrivateLinkService(pls driver.AzurePrivateLinkService) driver.AzurePrivateLinkService {
	out := pls
	out.Location = cmp.Or(out.Location, defaultLocation)

	if out.Alias == "" && out.Name != "" {
		out.Alias = privateLinkServiceAlias(out.Subscription, out.ResourceGroup, out.Name, out.Location)
	}
	out.Tags = maybeCopyTags(pls.Tags)

	if len(pls.LoadBalancerFrontendIDs) > 0 {
		out.LoadBalancerFrontendIDs = append([]string(nil), pls.LoadBalancerFrontendIDs...)
	}

	if len(pls.VisibilitySubscriptions) > 0 {
		out.VisibilitySubscriptions = append([]string(nil), pls.VisibilitySubscriptions...)
	}

	if len(pls.AutoApprovalSubs) > 0 {
		out.AutoApprovalSubs = append([]string(nil), pls.AutoApprovalSubs...)
	}

	if len(pls.Fqdns) > 0 {
		out.Fqdns = append([]string(nil), pls.Fqdns...)
	}

	if len(pls.IPConfigurations) > 0 {
		out.IPConfigurations = append([]driver.AzurePrivateLinkServiceIPConfiguration(nil), pls.IPConfigurations...)
	}

	return out
}
