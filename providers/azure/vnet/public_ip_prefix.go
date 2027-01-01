package vnet

import (
	"cmp"
	"context"
	"fmt"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Compile-time check that Mock serves the Azure public-IP-prefix surface.
var _ driver.AzurePublicIPPrefixes = (*Mock)(nil)

const (
	// defaultPrefixLength is applied when a createOrUpdate omits prefixLength, so a
	// prefix always resolves to a concrete CIDR.
	defaultPrefixLength = 28
	// octetMask masks a byte out of the block counter when composing the CIDR.
	octetMask = 0xFF
)

// prefixKey composes the store key from the ARM addressing pair. Resource-group
// names are case-insensitive in Azure, so it is lower-cased; the prefix name is
// preserved as-is, mirroring asgKey.
func prefixKey(sub, resourceGroup, name string) string {
	return scope.ARMKey(sub, groupKey(resourceGroup, name))
}

// PutAzurePublicIPPrefix creates or replaces a prefix in place, keyed by
// (resourceGroup, name). On create it allocates a deterministic CIDR of the
// requested size; on an idempotent re-PUT it preserves the existing IPPrefix and
// PrefixLength (both immutable in real Azure) and only refreshes the mutable
// fields.
//
//cloudemu:operation arm
//nolint:gocritic // hugeParam: prefix mirrors the AzurePublicIPPrefixes driver signature.
func (m *Mock) PutAzurePublicIPPrefix(
	ctx context.Context, prefix driver.AzurePublicIPPrefix,
) driver.AzurePublicIPPrefix {
	m.prefixMu.Lock()
	defer m.prefixMu.Unlock()

	stored := clonePrefix(prefix)
	stored.Subscription = cmp.Or(prefix.Subscription, m.subOf(ctx, m.azurePrefixes, groupKey(prefix.ResourceGroup, prefix.Name)))
	key := prefixKey(stored.Subscription, prefix.ResourceGroup, prefix.Name)

	if existing, ok := m.azurePrefixes.Get(key); ok {
		// Re-PUT: the synthesized CIDR and its length are immutable, so carry them
		// forward rather than re-allocating a second block.
		stored.IPPrefix = existing.IPPrefix
		stored.PrefixLength = existing.PrefixLength
	} else {
		if stored.PrefixLength <= 0 {
			stored.PrefixLength = defaultPrefixLength
		}

		stored.IPPrefix = m.allocatePrefixCIDR(stored.PrefixLength)
	}

	m.azurePrefixes.Set(key, stored)

	return clonePrefix(stored)
}

// allocatePrefixCIDR hands out the next unused /24 from the 10.0.0.0/8 pool and
// masks it to prefixLength, giving each prefix a distinct, aligned CIDR. The
// counter is monotonic (deterministic, no randomness) and, since Azure IPv4
// public-IP prefixes are /24-/31, the host bits always fit inside the last octet
// so the .0 base is aligned. Caller holds prefixMu.
func (m *Mock) allocatePrefixCIDR(prefixLength int32) string {
	block := m.nextPrefixBlock
	m.nextPrefixBlock++

	return fmt.Sprintf("10.%d.%d.0/%d", (block>>8)&octetMask, block&octetMask, prefixLength)
}

// GetAzurePublicIPPrefix returns the prefix identified by (resourceGroup, name).
func (m *Mock) GetAzurePublicIPPrefix(
	ctx context.Context, resourceGroup, name string,
) (driver.AzurePublicIPPrefix, bool) {
	prefix, ok := m.azurePrefixes.Get(prefixKey(m.subOf(ctx, m.azurePrefixes, groupKey(resourceGroup, name)), resourceGroup, name))
	if !ok {
		return driver.AzurePublicIPPrefix{}, false
	}

	return clonePrefix(prefix), true
}

// FindAzurePublicIPPrefix returns the prefix identified by (resourceGroup, name) or NotFound.
//
//cloudemu:name GetAzurePublicIPPrefix
func (m *Mock) FindAzurePublicIPPrefix(
	ctx context.Context, resourceGroup, name string,
) (driver.AzurePublicIPPrefix, error) {
	v, ok := m.GetAzurePublicIPPrefix(ctx, resourceGroup, name)

	return v, foundNamed(ok, "public IP prefix", name)
}

// DeleteAzurePublicIPPrefix removes the prefix, reporting whether it existed.
//
//cloudemu:operation arm
func (m *Mock) DeleteAzurePublicIPPrefix(ctx context.Context, resourceGroup, name string) bool {
	sub := m.subOf(ctx, m.azurePrefixes, groupKey(resourceGroup, name))
	defer m.Extensions().Deleted(ctx, nil, sub, resourceGroup, "Microsoft.Network/publicIPPrefixes", name)

	return m.azurePrefixes.Delete(prefixKey(sub, resourceGroup, name))
}

// ListAzurePublicIPPrefixes returns the prefixes in a resource group, or all when
// resourceGroup is empty (subscription-wide list), ordered by key.
func (m *Mock) ListAzurePublicIPPrefixes(
	ctx context.Context, resourceGroup string,
) []driver.AzurePublicIPPrefix {
	out := make([]driver.AzurePublicIPPrefix, 0)

	values := m.azurePrefixes.SortedValues()
	for i := range values {
		if resourceGroup != "" && !strings.EqualFold(values[i].ResourceGroup, resourceGroup) || !scope.Lists(ctx, values[i].Subscription) {
			continue
		}

		out = append(out, clonePrefix(values[i]))
	}

	return out
}

// clonePrefix deep-copies the tag map and zones slice so stored and returned
// values never alias a caller's containers.
//
//nolint:gocritic // hugeParam: prefix mirrors the AzurePublicIPPrefixes driver signature.
func clonePrefix(prefix driver.AzurePublicIPPrefix) driver.AzurePublicIPPrefix {
	out := driver.AzurePublicIPPrefix{
		Name:          prefix.Name,
		Subscription:  prefix.Subscription,
		ResourceGroup: prefix.ResourceGroup,
		Location:      cmp.Or(prefix.Location, defaultLocation),
		PrefixLength:  prefix.PrefixLength,
		IPPrefix:      prefix.IPPrefix,
		SKUName:       prefix.SKUName,
		SKUTier:       prefix.SKUTier,
	}

	if len(prefix.Tags) > 0 {
		out.Tags = copyTags(prefix.Tags)
	}

	if len(prefix.Zones) > 0 {
		out.Zones = append([]string(nil), prefix.Zones...)
	}

	return out
}
