package virtualmachines

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

var _ driver.AzureDedicatedHosts = (*Mock)(nil)

// Fault domain limits and license types real Azure accepts for dedicated
// hosts.
const (
	minHostGroupFaultDomains = 1
	maxHostGroupFaultDomains = 5

	hostLicenseNone              = "None"
	hostLicenseWindowsHybrid     = "Windows_Server_Hybrid"
	hostLicenseWindowsPerpetual  = "Windows_Server_Perpetual"
	armTimeLayout                = time.RFC3339Nano
	errPropertyChangeNotAllowed  = "Changing property '%s' is not allowed."
	propPlatformFaultDomainCount = "platformFaultDomainCount"
	propZones                    = "zones"
)

// validHostSKU reports whether sku is a dedicated host type such as
// DSv3-Type1: an alphanumeric family, "-Type" and a number.
func validHostSKU(sku string) bool {
	family, num, ok := strings.Cut(sku, "-Type")

	return ok && family != "" && num != "" && allRunes(family, isASCIIAlnum) && allRunes(num, isASCIIDigit)
}

func isASCIIDigit(r rune) bool { return r >= '0' && r <= '9' }

func isASCIIAlnum(r rune) bool {
	return isASCIIDigit(r) || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

func allRunes(s string, ok func(rune) bool) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return !ok(r) })
}

// sameZones compares two zone lists as sets: ARM does not care about order.
func sameZones(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}

	x, y := slices.Clone(a), slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)

	return slices.Equal(x, y)
}

// childKey keys a child resource by its parent's scope and its own name.
func childKey(subscription, resourceGroup, parent, name string) string {
	return scopedKey(subscription, resourceGroup, parent+"/"+name)
}

// sameLocation compares two ARM locations the way ARM does: case and spaces
// do not matter ("East US" is "eastus").
func sameLocation(a, b string) bool {
	norm := func(s string) string { return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(s), " ", "")) }

	return norm(a) == norm(b)
}

func cloneHostGroup(in *driver.AzureDedicatedHostGroup) driver.AzureDedicatedHostGroup {
	out := *in
	out.Tags = maps.Clone(in.Tags)
	out.Zones = slices.Clone(in.Zones)

	return out
}

func cloneHost(in *driver.AzureDedicatedHost) driver.AzureDedicatedHost {
	out := *in
	out.Tags = maps.Clone(in.Tags)

	if in.AutoReplaceOnFailure != nil {
		v := *in.AutoReplaceOnFailure
		out.AutoReplaceOnFailure = &v
	}

	return out
}

// PutDedicatedHostGroup creates or replaces a dedicated host group. The fault
// domain count and zones are fixed at creation.
//
//nolint:gocritic // group mirrors the interface's by-value request payload.
func (m *Mock) PutDedicatedHostGroup(
	_ context.Context, group driver.AzureDedicatedHostGroup,
) (*driver.AzureDedicatedHostGroup, error) {
	if err := requireLocation(group.Location); err != nil {
		return nil, err
	}

	if group.PlatformFaultDomainCount < minHostGroupFaultDomains || group.PlatformFaultDomainCount > maxHostGroupFaultDomains {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"The value %d of parameter 'platformFaultDomainCount' is out of range. The value must be between %d and %d.",
			group.PlatformFaultDomainCount, minHostGroupFaultDomains, maxHostGroupFaultDomains)
	}

	if len(group.Zones) > 1 {
		return nil, cerrors.New(cerrors.InvalidArgument, "A dedicated host group supports only a single availability zone.")
	}

	key := scopedKey(group.Subscription, group.ResourceGroup, group.Name)

	m.treeMu.Lock()
	defer m.treeMu.Unlock()

	if cur, ok := m.hostGroups.Get(key); ok {
		if cur.PlatformFaultDomainCount != group.PlatformFaultDomainCount {
			return nil, cerrors.Newf(cerrors.InvalidArgument, errPropertyChangeNotAllowed, propPlatformFaultDomainCount)
		}

		if !sameZones(cur.Zones, group.Zones) {
			return nil, cerrors.Newf(cerrors.InvalidArgument, errPropertyChangeNotAllowed, propZones)
		}
	}

	stored := cloneHostGroup(&group)
	m.hostGroups.Set(key, &stored)

	out := cloneHostGroup(&stored)

	return &out, nil
}

// GetDedicatedHostGroup returns one dedicated host group.
func (m *Mock) GetDedicatedHostGroup(
	_ context.Context, subscription, resourceGroup, name string,
) (*driver.AzureDedicatedHostGroup, error) {
	g, ok := m.hostGroups.Get(scopedKey(subscription, resourceGroup, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound,
			"The Resource 'Microsoft.Compute/hostGroups/%s' under resource group '%s' was not found.", name, resourceGroup)
	}

	out := cloneHostGroup(g)

	return &out, nil
}

// ListDedicatedHostGroups lists the groups of a subscription, optionally
// narrowed to one resource group.
func (m *Mock) ListDedicatedHostGroups(
	_ context.Context, subscription, resourceGroup string,
) ([]driver.AzureDedicatedHostGroup, error) {
	return sortedClones(m.hostGroups.All(), cloneHostGroup, func(g *driver.AzureDedicatedHostGroup) bool {
		return inScope(g.Subscription, g.ResourceGroup, subscription, resourceGroup)
	}), nil
}

// DeleteDedicatedHostGroup removes an empty host group.
func (m *Mock) DeleteDedicatedHostGroup(ctx context.Context, subscription, resourceGroup, name string) (err error) {
	defer m.Extensions().Deleted(ctx, &err, subscription, resourceGroup, "Microsoft.Compute/hostGroups", name)

	key := scopedKey(subscription, resourceGroup, name)

	m.treeMu.Lock()
	defer m.treeMu.Unlock()

	if _, ok := m.hostGroups.Get(key); !ok {
		return cerrors.Newf(cerrors.NotFound, "host group %q not found", name)
	}

	if len(m.hostsOf(subscription, resourceGroup, name)) > 0 {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"Host group '%s' cannot be deleted because it contains dedicated hosts. Delete the hosts first.", name)
	}

	m.hostGroups.Delete(key)

	return nil
}

// hostsOf returns the hosts of one group, ordered by key.
func (m *Mock) hostsOf(subscription, resourceGroup, group string) []driver.AzureDedicatedHost {
	return sortedClones(m.dedicatedHosts.All(), cloneHost, func(h *driver.AzureDedicatedHost) bool {
		return inScope(h.Subscription, h.ResourceGroup, subscription, resourceGroup) &&
			strings.EqualFold(h.HostGroup, group)
	})
}

// PutDedicatedHost creates or replaces a host in an existing group. The host
// sits in the group's location, its fault domain must exist in the group, and
// its SKU and fault domain are fixed at creation.
//
//cloudemu:operation arm
//nolint:gocritic // host mirrors the interface's by-value request payload.
func (m *Mock) PutDedicatedHost(_ context.Context, host driver.AzureDedicatedHost) (*driver.AzureDedicatedHost, error) {
	if err := requireLocation(host.Location); err != nil {
		return nil, err
	}

	m.treeMu.Lock()
	defer m.treeMu.Unlock()

	group, ok := m.hostGroups.Get(scopedKey(host.Subscription, host.ResourceGroup, host.HostGroup))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound,
			"The parent resource 'Microsoft.Compute/hostGroups/%s' under resource group '%s' was not found.",
			host.HostGroup, host.ResourceGroup)
	}

	if err := validateHost(&host, group); err != nil {
		return nil, err
	}

	key := childKey(host.Subscription, host.ResourceGroup, host.HostGroup, host.Name)
	now := m.opts.Clock.Now().UTC().Format(armTimeLayout)

	if cur, exists := m.dedicatedHosts.Get(key); exists {
		if err := checkHostImmutables(cur, &host); err != nil {
			return nil, err
		}

		host.HostID, host.TimeCreated, host.ProvisioningTime = cur.HostID, cur.TimeCreated, cur.ProvisioningTime
	} else {
		host.HostID, host.TimeCreated, host.ProvisioningTime = idgen.UUID(), now, now
	}

	stored := cloneHost(&host)
	m.dedicatedHosts.Set(key, &stored)

	out := cloneHost(&stored)

	return &out, nil
}

// validateHost checks a host against its group and fills its defaults.
func validateHost(host *driver.AzureDedicatedHost, group *driver.AzureDedicatedHostGroup) error {
	if host.Location != "" && !sameLocation(host.Location, group.Location) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"The dedicated host location '%s' must match the host group location '%s'.", host.Location, group.Location)
	}

	host.Location = group.Location

	if !validHostSKU(host.SKUName) {
		return cerrors.Newf(cerrors.InvalidArgument, "The dedicated host sku '%s' is not valid.", host.SKUName)
	}

	if host.PlatformFaultDomain < 0 || host.PlatformFaultDomain >= group.PlatformFaultDomainCount {
		return cerrors.Newf(cerrors.InvalidArgument,
			"The platformFaultDomain %d is out of range. Host group '%s' has %d fault domains.",
			host.PlatformFaultDomain, group.Name, group.PlatformFaultDomainCount)
	}

	if host.AutoReplaceOnFailure == nil {
		v := true
		host.AutoReplaceOnFailure = &v
	}

	switch host.LicenseType {
	case "":
		host.LicenseType = hostLicenseNone
	case hostLicenseNone, hostLicenseWindowsHybrid, hostLicenseWindowsPerpetual:
	default:
		return cerrors.Newf(cerrors.InvalidArgument, "The licenseType '%s' is not valid.", host.LicenseType)
	}

	return nil
}

func checkHostImmutables(cur, next *driver.AzureDedicatedHost) error {
	if !strings.EqualFold(cur.SKUName, next.SKUName) {
		return cerrors.Newf(cerrors.InvalidArgument, errPropertyChangeNotAllowed, "sku")
	}

	if cur.PlatformFaultDomain != next.PlatformFaultDomain {
		return cerrors.Newf(cerrors.InvalidArgument, errPropertyChangeNotAllowed, "platformFaultDomain")
	}

	return nil
}

// GetDedicatedHost returns one host.
func (m *Mock) GetDedicatedHost(
	_ context.Context, subscription, resourceGroup, group, name string,
) (*driver.AzureDedicatedHost, error) {
	h, ok := m.dedicatedHosts.Get(childKey(subscription, resourceGroup, group, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound,
			"The Resource 'Microsoft.Compute/hostGroups/%s/hosts/%s' under resource group '%s' was not found.",
			group, name, resourceGroup)
	}

	out := cloneHost(h)

	return &out, nil
}

// ListDedicatedHosts lists the hosts of a group, which must exist.
func (m *Mock) ListDedicatedHosts(
	ctx context.Context, subscription, resourceGroup, group string,
) ([]driver.AzureDedicatedHost, error) {
	if _, err := m.GetDedicatedHostGroup(ctx, subscription, resourceGroup, group); err != nil {
		return nil, err
	}

	return m.hostsOf(subscription, resourceGroup, group), nil
}

// DeleteDedicatedHost removes a host.
//
//cloudemu:operation arm
func (m *Mock) DeleteDedicatedHost(ctx context.Context, subscription, resourceGroup, group, name string) (err error) {
	defer m.Extensions().Deleted(ctx, &err, subscription, resourceGroup, "Microsoft.Compute/hostGroups/hosts", group, name)

	m.treeMu.Lock()
	defer m.treeMu.Unlock()

	if !m.dedicatedHosts.Delete(childKey(subscription, resourceGroup, group, name)) {
		return cerrors.Newf(cerrors.NotFound, "dedicated host %q not found", name)
	}

	return nil
}

// RedeployDedicatedHost moves a host to another node, which leaves it as it is.
//
//cloudemu:operation arm
func (m *Mock) RedeployDedicatedHost(_ context.Context, subscription, resourceGroup, group, name string) error {
	if !m.dedicatedHosts.Has(childKey(subscription, resourceGroup, group, name)) {
		return cerrors.Newf(cerrors.NotFound, "dedicated host %q not found", name)
	}

	return nil
}

// AllDedicatedHostGroups lists every group across subscriptions, for the
// cross-service inventory.
func (m *Mock) AllDedicatedHostGroups(_ context.Context) ([]driver.AzureDedicatedHostGroup, error) {
	return sortedClones(m.hostGroups.All(), cloneHostGroup, nil), nil
}

// AllDedicatedHosts lists every host across subscriptions, for the
// cross-service inventory.
func (m *Mock) AllDedicatedHosts(_ context.Context) ([]driver.AzureDedicatedHost, error) {
	return sortedClones(m.dedicatedHosts.All(), cloneHost, nil), nil
}
