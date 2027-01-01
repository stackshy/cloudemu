// Package bastion provides an in-memory implementation of the Azure Bastion
// (Microsoft.Network/bastionHosts) control plane. The ARM body is stored
// natively (its shape has no cross-cloud equivalent), keyed by (resourceGroup,
// name).
package bastion

import (
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/bastion/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Compile-time check that Mock implements the Bastion host store.
var _ driver.BastionHosts = (*Mock)(nil)

const (
	skuDeveloper = "Developer"
	skuBasic     = "Basic"
	// skuStandard is the sku Azure applies when a request omits it.
	skuStandard = "Standard"
	skuPremium  = "Premium"
	// defaultScaleUnits is the scale-unit count Azure applies when a request
	// omits scaleUnits (the fixed Basic count and the Standard/Premium minimum).
	defaultScaleUnits = 2
	minScaleUnits     = 2
	maxScaleUnits     = 50
	// subnetName is the only name Azure accepts for the subnet of a host.
	subnetName = "AzureBastionSubnet"
	// dnsNamePrefix / dnsNameSuffix bracket the computed, globally-addressable
	// bastion DNS name (bst-<guid>.bastion.azure.com).
	dnsNamePrefix = "bst-"
	dnsNameSuffix = ".bastion.azure.com"
)

// Mock is an in-memory Azure Bastion host store.
type Mock struct {
	containers.Reporter

	hosts *memstore.Store[driver.BastionHost]
	opts  *config.Options

	writes *memstore.Counter // of the whole state, for Generation
}

// New creates a new Azure Bastion mock with the given options.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes: writes,
		hosts:  memstore.New[driver.BastionHost](counted),
		opts:   opts,
	}
}

// key keys a store by (resourceGroup, name). ARM names are case-insensitive, so
// the key is lower-cased to resolve differently-cased GET/DELETE requests to the
// same resource and keep a re-PUT an in-place update rather than a duplicate.
// Only the map key is normalized; the stored body preserves the original casing.
func key(sub, rg, name string) string {
	return scope.ARMKey(sub, strings.ToLower(rg)+"/"+strings.ToLower(name))
}

// bastionDNSName derives the stable, deterministic dnsName for a host from its
// (resourceGroup, name) key. The same host always yields the same name so it
// never drifts across GETs.
func bastionDNSName(seed string) string {
	return dnsNamePrefix + idgen.SyntheticGUID(seed) + dnsNameSuffix
}

// sub is the subscription of the call about (rg, name), see scope.SubscriptionHolding.
func (m *Mock) sub(ctx context.Context, rg, name string) string {
	return scope.SubscriptionHolding(ctx, m.hosts, m.opts.AccountID, strings.ToLower(rg)+"/"+strings.ToLower(name))
}

// CreateOrUpdateBastionHost stores host as a full replace and reports whether it
// did not previously exist. It injects the sku/scaleUnits defaults and, on first
// create, a stable dnsName that is preserved unchanged across later updates.
//
//nolint:gocritic // hugeParam: value copied defensively.
func (m *Mock) CreateOrUpdateBastionHost(
	ctx context.Context, rg, name string, host driver.BastionHost,
) (*driver.BastionHost, bool, error) {
	sub := m.sub(ctx, rg, name)
	if name == "" {
		return nil, false, cerrors.New(cerrors.InvalidArgument, "bastion host name is required")
	}

	stored := cloneHost(host)
	stored.Name = name
	stored.ResourceGroup = rg
	stored.Subscription = sub

	sku, err := canonicalSKU(stored.SKUName)
	if err != nil {
		return nil, false, err
	}

	stored.SKUName = sku

	if stored.ScaleUnits == 0 && !stored.ScaleUnitsSet {
		stored.ScaleUnits = defaultScaleUnits
	}

	stored.ScaleUnitsSet = false

	if err = validateHost(&stored); err != nil {
		return nil, false, err
	}

	existing, existed := m.hosts.Get(key(sub, rg, name))

	switch {
	case existed && existing.DNSName != "":
		stored.DNSName = existing.DNSName
	case stored.DNSName == "":
		stored.DNSName = bastionDNSName(key(sub, rg, name))
	}

	m.hosts.Set(key(sub, rg, name), stored)

	out := cloneHost(stored)

	return &out, !existed, nil
}

func canonicalSKU(name string) (string, error) {
	switch {
	case name == "" || strings.EqualFold(name, skuStandard):
		return skuStandard, nil
	case strings.EqualFold(name, skuDeveloper):
		return skuDeveloper, nil
	case strings.EqualFold(name, skuBasic):
		return skuBasic, nil
	case strings.EqualFold(name, skuPremium):
		return skuPremium, nil
	default:
		return "", cerrors.Newf(cerrors.InvalidArgument,
			"Invalid Bastion host sku %q. Allowed values are Developer, Basic, Standard, Premium.", name)
	}
}

func validateHost(host *driver.BastionHost) error {
	if err := checkScaleUnits(host.SKUName, host.ScaleUnits); err != nil {
		return err
	}

	if err := checkStandardFeatures(host); err != nil {
		return err
	}

	if err := checkPremiumFeatures(host); err != nil {
		return err
	}

	return checkIPConfigurations(host)
}

func checkScaleUnits(sku string, units int) error {
	if units < minScaleUnits || units > maxScaleUnits {
		return cerrors.Newf(cerrors.InvalidArgument,
			"scaleUnits must be between %d and %d, got %d.", minScaleUnits, maxScaleUnits, units)
	}

	if sku != skuStandard && sku != skuPremium && units != defaultScaleUnits {
		return cerrors.Newf(cerrors.InvalidArgument,
			"scaleUnits cannot be set to %d for Bastion host sku %s; host scaling requires Standard or Premium.", units, sku)
	}

	return nil
}

func checkStandardFeatures(host *driver.BastionHost) error {
	if host.SKUName == skuStandard || host.SKUName == skuPremium {
		return nil
	}

	for _, f := range []struct {
		name    string
		enabled bool
	}{
		{"enableTunneling", flagEnabled(host.EnableTunneling)},
		{"enableShareableLink", flagEnabled(host.EnableShareableLink)},
		{"enableIpConnect", flagEnabled(host.EnableIPConnect)},
		{"enableFileCopy", flagEnabled(host.EnableFileCopy)},
		{"disableCopyPaste", flagEnabled(host.DisableCopyPaste)},
	} {
		if f.enabled {
			return cerrors.Newf(cerrors.InvalidArgument,
				"%s requires Bastion host sku Standard or Premium, not %s.", f.name, host.SKUName)
		}
	}

	return nil
}

func checkPremiumFeatures(host *driver.BastionHost) error {
	if host.SKUName == skuPremium {
		return nil
	}

	for _, prop := range []string{"enableSessionRecording", "enablePrivateOnlyBastion"} {
		if otherPropTrue(host.OtherProps, prop) {
			return cerrors.Newf(cerrors.InvalidArgument,
				"%s requires Bastion host sku Premium, not %s.", prop, host.SKUName)
		}
	}

	return nil
}

func checkIPConfigurations(host *driver.BastionHost) error {
	if host.SKUName != skuDeveloper && len(host.IPConfigurations) == 0 {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Bastion host sku %s requires at least one ipConfiguration.", host.SKUName)
	}

	return checkSubnets(host.IPConfigurations)
}

func flagEnabled(p *bool) bool {
	return p != nil && *p
}

func otherPropTrue(props map[string]any, name string) bool {
	v, ok := props[name].(bool)

	return ok && v
}

// checkSubnets refuses a subnet that does not have the name Azure requires.
func checkSubnets(configs []driver.BastionHostIPConfig) error {
	for i := range configs {
		subnet := configs[i].SubnetID
		if subnet != "" && subnet[strings.LastIndex(subnet, "/")+1:] != subnetName {
			return cerrors.Newf(cerrors.InvalidArgument, "Subnet %s used by Bastion host must be named %s.", subnet, subnetName)
		}
	}

	return nil
}

// GetBastionHost returns the stored host.
func (m *Mock) GetBastionHost(ctx context.Context, rg, name string) (*driver.BastionHost, error) {
	sub := m.sub(ctx, rg, name)
	host, ok := m.hosts.Get(key(sub, rg, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "bastion host %q not found", name)
	}

	out := cloneHost(host)

	return &out, nil
}

// UpdateBastionHostTags replaces the tags of an existing host atomically
// without revalidating unchanged settings. A nil tags map leaves existing tags
// untouched; a non-nil map (including empty) replaces them wholesale.
func (m *Mock) UpdateBastionHostTags(
	ctx context.Context, rg, name string, tags map[string]string,
) (*driver.BastionHost, error) {
	sub := m.sub(ctx, rg, name)
	var out driver.BastionHost

	found, err := m.hosts.Mutate(key(sub, rg, name), func(h *driver.BastionHost) error {
		if tags != nil {
			h.Tags = cloneStringMap(tags)
		}

		out = cloneHost(*h)

		return nil
	})
	if err != nil {
		return nil, err
	}

	if !found {
		return nil, cerrors.Newf(cerrors.NotFound, "bastion host %q not found", name)
	}

	return &out, nil
}

// DeleteBastionHost removes the stored host.
func (m *Mock) DeleteBastionHost(ctx context.Context, rg, name string) (err error) {
	sub := m.sub(ctx, rg, name)
	defer m.Extensions().Deleted(ctx, &err, sub, rg, "Microsoft.Network/bastionHosts", name)

	if !m.hosts.Delete(key(sub, rg, name)) {
		return cerrors.Newf(cerrors.NotFound, "bastion host %q not found", name)
	}

	return nil
}

// ListBastionHosts returns the hosts in rg, or all when rg is empty
// (subscription-wide list).
func (m *Mock) ListBastionHosts(ctx context.Context, rg string) ([]driver.BastionHost, error) {
	all := m.hosts.SortedValues()

	out := make([]driver.BastionHost, 0, len(all))

	for i := range all {
		if rg != "" && !strings.EqualFold(all[i].ResourceGroup, rg) || !scope.Lists(ctx, all[i].Subscription) {
			continue
		}

		out = append(out, cloneHost(all[i]))
	}

	return out, nil
}

// cloneHost deep-copies a host so stored and returned values never alias a
// caller's maps, slices or flag pointers.
//
//nolint:gocritic // hugeParam: clone by value is the intent.
func cloneHost(h driver.BastionHost) driver.BastionHost {
	out := h
	out.Zones = append([]string(nil), h.Zones...)
	out.Tags = cloneStringMap(h.Tags)
	out.OtherProps = cloneAnyMap(h.OtherProps)
	out.IPConfigurations = append([]driver.BastionHostIPConfig(nil), h.IPConfigurations...)
	out.DisableCopyPaste = cloneBool(h.DisableCopyPaste)
	out.EnableTunneling = cloneBool(h.EnableTunneling)
	out.EnableIPConnect = cloneBool(h.EnableIPConnect)
	out.EnableShareableLink = cloneBool(h.EnableShareableLink)
	out.EnableFileCopy = cloneBool(h.EnableFileCopy)
	out.EnableKerberos = cloneBool(h.EnableKerberos)

	return out
}

// cloneBool copies a *bool so stored and returned flags never alias.
func cloneBool(p *bool) *bool {
	if p == nil {
		return nil
	}

	v := *p

	return &v
}

// cloneAnyMap deep-copies a generic JSON map so no request-owned map or slice is
// aliased into the store.
func cloneAnyMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}

	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = cloneAnyValue(v)
	}

	return out
}

// cloneAnyValue recursively deep-copies a decoded JSON value.
func cloneAnyValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		return cloneAnyMap(t)
	case []any:
		out := make([]any, len(t))
		for i := range t {
			out[i] = cloneAnyValue(t[i])
		}

		return out
	default:
		return v
	}
}

// cloneStringMap copies a string map, or returns nil for an empty one.
func cloneStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}

	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}

	return out
}
