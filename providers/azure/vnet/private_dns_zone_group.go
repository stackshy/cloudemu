package vnet

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// Compile-time check that Mock serves private endpoint DNS zone groups.
var _ driver.AzurePrivateDNSZoneGroups = (*Mock)(nil)

// maxDNSZoneConfigs is how many privateDnsZoneConfigs ARM accepts in a group.
const maxDNSZoneConfigs = 5

// PutAzurePrivateDNSZoneGroup creates or replaces a DNS zone group on a
// private endpoint. Each config needs a privateDnsZoneId, config names are
// unique in the group, and a group holds at most five configs.
//
//cloudemu:operation arm
func (m *Mock) PutAzurePrivateDNSZoneGroup(
	_ context.Context, resourceGroup, endpoint string, group driver.AzurePrivateDNSZoneGroup,
) (driver.AzurePrivateDNSZoneGroup, bool, error) {
	if err := validateDNSZoneGroup(&group); err != nil {
		return driver.AzurePrivateDNSZoneGroup{}, false, err
	}

	m.peMu.Lock()
	defer m.peMu.Unlock()

	key := privateLinkKey(resourceGroup, endpoint)

	pe, ok := m.azurePrivateEndpoints.Get(key)
	if !ok {
		return driver.AzurePrivateDNSZoneGroup{}, false, privateEndpointNotFound(endpoint)
	}

	groups := cloneDNSZoneGroups(pe.DNSZoneGroups)
	stored := cloneDNSZoneGroups([]driver.AzurePrivateDNSZoneGroup{group})[0]
	created := true

	for i := range groups {
		if strings.EqualFold(groups[i].Name, group.Name) {
			groups[i] = stored
			created = false
		}
	}

	if created {
		groups = append(groups, stored)
	}

	pe.DNSZoneGroups = groups
	m.azurePrivateEndpoints.Set(key, pe)

	return stored, created, nil
}

func validateDNSZoneGroup(group *driver.AzurePrivateDNSZoneGroup) error {
	if len(group.Configs) > maxDNSZoneConfigs {
		return cerrors.Newf(cerrors.InvalidArgument,
			"private DNS zone group %s has %d privateDnsZoneConfigs; at most %d are allowed",
			group.Name, len(group.Configs), maxDNSZoneConfigs)
	}

	seen := map[string]bool{}

	for _, c := range group.Configs {
		if c.PrivateDNSZoneID == "" {
			return cerrors.Newf(cerrors.InvalidArgument,
				"privateDnsZoneConfigs entry %q of group %s has no privateDnsZoneId", c.Name, group.Name)
		}

		if seen[strings.ToLower(c.Name)] {
			return cerrors.Newf(cerrors.InvalidArgument,
				"privateDnsZoneConfigs name %q is used twice in group %s", c.Name, group.Name)
		}

		seen[strings.ToLower(c.Name)] = true
	}

	return nil
}

// GetAzurePrivateDNSZoneGroup returns one DNS zone group of an endpoint.
func (m *Mock) GetAzurePrivateDNSZoneGroup(
	_ context.Context, resourceGroup, endpoint, name string,
) (driver.AzurePrivateDNSZoneGroup, error) {
	pe, ok := m.azurePrivateEndpoints.Get(privateLinkKey(resourceGroup, endpoint))
	if !ok {
		return driver.AzurePrivateDNSZoneGroup{}, privateEndpointNotFound(endpoint)
	}

	for i := range pe.DNSZoneGroups {
		if strings.EqualFold(pe.DNSZoneGroups[i].Name, name) {
			return cloneDNSZoneGroups(pe.DNSZoneGroups[i : i+1])[0], nil
		}
	}

	return driver.AzurePrivateDNSZoneGroup{}, cerrors.Newf(cerrors.NotFound,
		"private DNS zone group %s not found on private endpoint %s", name, endpoint)
}

// DeleteAzurePrivateDNSZoneGroup removes one DNS zone group of an endpoint.
//
//cloudemu:operation arm
func (m *Mock) DeleteAzurePrivateDNSZoneGroup(_ context.Context, resourceGroup, endpoint, name string) error {
	m.peMu.Lock()
	defer m.peMu.Unlock()

	key := privateLinkKey(resourceGroup, endpoint)

	pe, ok := m.azurePrivateEndpoints.Get(key)
	if !ok {
		return privateEndpointNotFound(endpoint)
	}

	kept := make([]driver.AzurePrivateDNSZoneGroup, 0, len(pe.DNSZoneGroups))

	for i := range pe.DNSZoneGroups {
		if !strings.EqualFold(pe.DNSZoneGroups[i].Name, name) {
			kept = append(kept, pe.DNSZoneGroups[i])
		}
	}

	if len(kept) == len(pe.DNSZoneGroups) {
		return cerrors.Newf(cerrors.NotFound, "private DNS zone group %s not found on private endpoint %s", name, endpoint)
	}

	pe.DNSZoneGroups = cloneDNSZoneGroups(kept)
	m.azurePrivateEndpoints.Set(key, pe)

	return nil
}

// ListAzurePrivateDNSZoneGroups returns an endpoint's DNS zone groups.
func (m *Mock) ListAzurePrivateDNSZoneGroups(
	_ context.Context, resourceGroup, endpoint string,
) ([]driver.AzurePrivateDNSZoneGroup, error) {
	pe, ok := m.azurePrivateEndpoints.Get(privateLinkKey(resourceGroup, endpoint))
	if !ok {
		return nil, privateEndpointNotFound(endpoint)
	}

	out := cloneDNSZoneGroups(pe.DNSZoneGroups)
	if out == nil {
		out = []driver.AzurePrivateDNSZoneGroup{}
	}

	return out, nil
}

func privateEndpointNotFound(name string) error {
	return cerrors.Newf(cerrors.NotFound, "private endpoint %s not found", name)
}

func cloneDNSZoneGroups(in []driver.AzurePrivateDNSZoneGroup) []driver.AzurePrivateDNSZoneGroup {
	if len(in) == 0 {
		return nil
	}

	out := make([]driver.AzurePrivateDNSZoneGroup, len(in))
	for i := range in {
		out[i] = driver.AzurePrivateDNSZoneGroup{
			Name:    in[i].Name,
			Configs: append([]driver.AzurePrivateDNSZoneConfig(nil), in[i].Configs...),
		}
	}

	return out
}
