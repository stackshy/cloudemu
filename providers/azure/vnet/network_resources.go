package vnet

import (
	"cmp"
	"context"
	"net"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Compile-time check that Mock serves the verbatim Azure network resources.
var _ driver.AzureNetworkResources = (*Mock)(nil)

// Virtual WAN types and the defaults ARM fills in on a virtualWans PUT.
const (
	vwanTypeStandard        = "Standard"
	vwanTypeBasic           = "Basic"
	vwanO365CategoryNone    = "None"
	ipRangeSeparator        = "-"
	propIPAddresses         = "ipAddresses"
	propVWANType            = "type"
	propAllowBranchToBranch = "allowBranchToBranchTraffic"
	propDisableVPNEncrypt   = "disableVpnEncryption"
	propO365Category        = "office365LocalBreakoutCategory"
)

func netResourceKey(sub, resourceType, resourceGroup, name string) string {
	return scope.ARMKey(sub, netResourceLocal(resourceType, resourceGroup, name))
}

func netResourceLocal(resourceType, resourceGroup, name string) string {
	return strings.ToLower(resourceType) + "/" + strings.ToLower(resourceGroup) + "/" + strings.ToLower(name)
}

func (m *Mock) netSub(ctx context.Context, resourceType, resourceGroup, name string) string {
	return m.subOf(ctx, m.azureNetResources, netResourceLocal(resourceType, resourceGroup, name))
}

func knownNetResourceType(t string) bool {
	switch t {
	case driver.AzureTypeNetworkWatchers, driver.AzureTypeDdosProtectionPlans, driver.AzureTypeVirtualWans,
		driver.AzureTypeIPGroups, driver.AzureTypeServiceEndpointPolicies:
		return true
	}

	return false
}

// PutAzureNetworkResource validates res for its type, applies the type's
// defaults and stores it as a full replace, keeping the ResourceGUID of an
// existing resource.
//
//cloudemu:operation arm
//nolint:gocritic // hugeParam: the value is copied defensively below.
func (m *Mock) PutAzureNetworkResource(
	ctx context.Context, res driver.AzureNetworkResource,
) (driver.AzureNetworkResource, bool, error) {
	if !knownNetResourceType(res.Type) {
		return driver.AzureNetworkResource{}, false, cerrors.Newf(cerrors.InvalidArgument, "unsupported resource type %q", res.Type)
	}

	if res.ResourceGroup == "" || res.Name == "" {
		return driver.AzureNetworkResource{}, false, cerrors.New(cerrors.InvalidArgument, "resource group and name are required")
	}

	m.netResMu.Lock()
	defer m.netResMu.Unlock()

	sub := cmp.Or(res.Subscription, m.netSub(ctx, res.Type, res.ResourceGroup, res.Name))
	key := netResourceKey(sub, res.Type, res.ResourceGroup, res.Name)
	prev, existed := m.azureNetResources.Get(key)

	stored := cloneNetResource(res)
	stored.Subscription = sub

	if stored.Properties == nil {
		stored.Properties = map[string]any{}
	}

	if err := m.validateNetResource(&stored, key); err != nil {
		return driver.AzureNetworkResource{}, false, err
	}

	applyNetResourceDefaults(&stored)

	stored.ResourceGUID = generateGUID()
	if existed && prev.ResourceGUID != "" {
		stored.ResourceGUID = prev.ResourceGUID
	}

	m.azureNetResources.Set(key, stored)

	return cloneNetResource(stored), !existed, nil
}

// validateNetResource applies the per-type rules: a subscription holds one
// network watcher per region, IP group entries are addresses, CIDRs or
// ranges, and a virtual WAN is Basic or Standard.
func (m *Mock) validateNetResource(res *driver.AzureNetworkResource, key string) error {
	switch res.Type {
	case driver.AzureTypeNetworkWatchers:
		return m.checkWatcherRegion(res, key)
	case driver.AzureTypeIPGroups:
		return validateIPGroupAddresses(res.Properties[propIPAddresses])
	case driver.AzureTypeVirtualWans:
		if t, ok := res.Properties[propVWANType].(string); ok && t != vwanTypeStandard && t != vwanTypeBasic {
			return cerrors.Newf(cerrors.InvalidArgument, "virtual WAN type %q is not Basic or Standard", t)
		}
	}

	return nil
}

// checkWatcherRegion refuses a second network watcher in a region.
func (m *Mock) checkWatcherRegion(res *driver.AzureNetworkResource, key string) error {
	for k, other := range m.azureNetResources.All() {
		if k != key && strings.EqualFold(other.Subscription, res.Subscription) && other.Type == res.Type &&
			strings.EqualFold(other.Location, res.Location) {
			return cerrors.New(cerrors.ResourceExhausted,
				"Cannot create more than 1 network watchers for this subscription in this region.")
		}
	}

	return nil
}

// validateIPGroupAddresses checks each ipAddresses entry is an IP address, a
// CIDR block or an "a-b" range.
func validateIPGroupAddresses(v any) error {
	if v == nil {
		return nil
	}

	list, ok := v.([]any)
	if !ok {
		return cerrors.New(cerrors.InvalidArgument, "ipAddresses must be an array of strings")
	}

	for _, raw := range list {
		s, _ := raw.(string)
		if !validIPGroupEntry(s) {
			return cerrors.Newf(cerrors.InvalidArgument,
				"IP group entry %q is not a valid IP address, CIDR block or IP address range", s)
		}
	}

	return nil
}

func validIPGroupEntry(s string) bool {
	if net.ParseIP(s) != nil {
		return true
	}

	if _, _, err := net.ParseCIDR(s); err == nil {
		return true
	}

	lo, hi, found := strings.Cut(s, ipRangeSeparator)
	if !found {
		return false
	}

	return net.ParseIP(strings.TrimSpace(lo)) != nil && net.ParseIP(strings.TrimSpace(hi)) != nil
}

// applyNetResourceDefaults fills the properties ARM defaults when a PUT
// leaves them out.
func applyNetResourceDefaults(res *driver.AzureNetworkResource) {
	if res.Type != driver.AzureTypeVirtualWans {
		return
	}

	defaults := map[string]any{
		propVWANType:            vwanTypeStandard,
		propAllowBranchToBranch: true,
		propDisableVPNEncrypt:   false,
		propO365Category:        vwanO365CategoryNone,
	}

	for k, v := range defaults {
		if _, ok := res.Properties[k]; !ok {
			res.Properties[k] = v
		}
	}
}

// GetAzureNetworkResource returns one resource.
func (m *Mock) GetAzureNetworkResource(
	ctx context.Context, resourceType, resourceGroup, name string,
) (driver.AzureNetworkResource, error) {
	res, ok := m.azureNetResources.Get(netResourceKey(m.netSub(ctx, resourceType, resourceGroup, name), resourceType, resourceGroup, name))
	if !ok {
		return driver.AzureNetworkResource{}, cerrors.Newf(cerrors.NotFound,
			"The Resource 'Microsoft.Network/%s/%s' under resource group '%s' was not found.", resourceType, name, resourceGroup)
	}

	return cloneNetResource(res), nil
}

// DeleteAzureNetworkResource removes one resource.
//
//cloudemu:operation arm
func (m *Mock) DeleteAzureNetworkResource(ctx context.Context, resourceType, resourceGroup, name string) (err error) {
	sub := m.netSub(ctx, resourceType, resourceGroup, name)
	defer m.Extensions().Deleted(ctx, &err, sub, resourceGroup, "Microsoft.Network/"+resourceType, name)

	if !m.azureNetResources.Delete(netResourceKey(sub, resourceType, resourceGroup, name)) {
		return cerrors.Newf(cerrors.NotFound,
			"The Resource 'Microsoft.Network/%s/%s' under resource group '%s' was not found.", resourceType, name, resourceGroup)
	}

	return nil
}

// ListAzureNetworkResources returns the resources of one type in a resource
// group, or in every group when resourceGroup is empty.
func (m *Mock) ListAzureNetworkResources(
	ctx context.Context, resourceType, resourceGroup string,
) []driver.AzureNetworkResource {
	out := make([]driver.AzureNetworkResource, 0)

	for _, res := range m.azureNetResources.SortedValues() {
		if !strings.EqualFold(res.Type, resourceType) {
			continue
		}

		if resourceGroup != "" && !strings.EqualFold(res.ResourceGroup, resourceGroup) || !scope.Lists(ctx, res.Subscription) {
			continue
		}

		out = append(out, cloneNetResource(res))
	}

	return out
}

//nolint:gocritic // hugeParam: returns a deep copy of the value.
func cloneNetResource(res driver.AzureNetworkResource) driver.AzureNetworkResource {
	out := res
	out.Location = cmp.Or(out.Location, defaultLocation)
	out.Tags = copyTags(res.Tags)
	out.Properties = cloneJSONMap(res.Properties)

	return out
}

// cloneJSONMap deep-copies a decoded JSON object.
func cloneJSONMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}

	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = cloneJSONValue(v)
	}

	return out
}

func cloneJSONValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		return cloneJSONMap(t)
	case []any:
		out := make([]any, len(t))
		for i := range t {
			out[i] = cloneJSONValue(t[i])
		}

		return out
	default:
		return v
	}
}
