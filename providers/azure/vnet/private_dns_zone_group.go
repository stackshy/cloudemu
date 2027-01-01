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
// private endpoint and writes the endpoint's A record into its zones. Each
// config names an existing private DNS zone, config names are unique in the
// group, and a group holds at most five configs.
//
//cloudemu:operation arm
func (m *Mock) PutAzurePrivateDNSZoneGroup(
	ctx context.Context, resourceGroup, endpoint string, group driver.AzurePrivateDNSZoneGroup,
) (driver.AzurePrivateDNSZoneGroup, bool, error) {
	if err := validateDNSZoneGroup(&group); err != nil {
		return driver.AzurePrivateDNSZoneGroup{}, false, err
	}

	pe, ok := m.azurePrivateEndpoints.Get(m.endpointKey(ctx, resourceGroup, endpoint))
	if !ok {
		return driver.AzurePrivateDNSZoneGroup{}, false, privateEndpointNotFound(endpoint)
	}

	if err := m.checkDNSZones(ctx, &pe, &group); err != nil {
		return driver.AzurePrivateDNSZoneGroup{}, false, err
	}

	stored := cloneDNSZoneGroups([]driver.AzurePrivateDNSZoneGroup{group})
	for i := range stored[0].Configs {
		stored[0].Configs[i].RecordSets = nil
	}

	prev, err := m.changeZoneGroup(ctx, resourceGroup, endpoint, group.Name, &stored[0])
	if err != nil {
		return driver.AzurePrivateDNSZoneGroup{}, false, err
	}

	return m.withRecordSets(&pe, stored)[0], prev == nil, nil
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
	ctx context.Context, resourceGroup, endpoint, name string,
) (driver.AzurePrivateDNSZoneGroup, error) {
	pe, ok := m.azurePrivateEndpoints.Get(m.endpointKey(ctx, resourceGroup, endpoint))
	if !ok {
		return driver.AzurePrivateDNSZoneGroup{}, privateEndpointNotFound(endpoint)
	}

	for i := range pe.DNSZoneGroups {
		if strings.EqualFold(pe.DNSZoneGroups[i].Name, name) {
			return m.withRecordSets(&pe, pe.DNSZoneGroups[i:i+1])[0], nil
		}
	}

	return driver.AzurePrivateDNSZoneGroup{}, cerrors.Newf(cerrors.NotFound,
		"private DNS zone group %s not found on private endpoint %s", name, endpoint)
}

// DeleteAzurePrivateDNSZoneGroup removes one DNS zone group of an endpoint and
// the records it wrote.
//
//cloudemu:operation arm
func (m *Mock) DeleteAzurePrivateDNSZoneGroup(ctx context.Context, resourceGroup, endpoint, name string) (err error) {
	sub := m.subOf(ctx, m.azurePrivateEndpoints, groupKey(resourceGroup, endpoint))
	defer m.Extensions().Deleted(ctx, &err, sub, resourceGroup, "Microsoft.Network/privateEndpoints/privateDnsZoneGroups", endpoint, name)

	prev, err := m.changeZoneGroup(ctx, resourceGroup, endpoint, name, nil)
	if err != nil {
		return err
	}

	if prev == nil {
		return cerrors.Newf(cerrors.NotFound, "private DNS zone group %s not found on private endpoint %s", name, endpoint)
	}

	return nil
}

// ListAzurePrivateDNSZoneGroups returns an endpoint's DNS zone groups.
func (m *Mock) ListAzurePrivateDNSZoneGroups(
	ctx context.Context, resourceGroup, endpoint string,
) ([]driver.AzurePrivateDNSZoneGroup, error) {
	pe, ok := m.azurePrivateEndpoints.Get(m.endpointKey(ctx, resourceGroup, endpoint))
	if !ok {
		return nil, privateEndpointNotFound(endpoint)
	}

	out := m.withRecordSets(&pe, pe.DNSZoneGroups)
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
