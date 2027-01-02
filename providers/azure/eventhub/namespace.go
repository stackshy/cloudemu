package eventhub

import (
	"cmp"
	"context"
	"maps"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/eventhub/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	defaultLocation = "eastus"
	defaultSKU      = "Standard"
	defaultCapacity = 1
	// https://learn.microsoft.com/azure/event-hubs/event-hubs-quotas
	maxThroughputUnits = 40
	// hostSuffix is the DNS suffix of a namespace's AMQP and Kafka endpoint.
	hostSuffix = ".servicebus.windows.net"
)

// namespaceData is a stored namespace with everything it owns.
type namespaceData struct {
	Namespace driver.Namespace    `json:"namespace"`
	Hubs      map[string]*hubData `json:"hubs"`
	Rules     map[string]ruleData `json:"rules"`
	// NetworkRuleSet is nil until first written.
	NetworkRuleSet *driver.NetworkRuleSet `json:"networkRuleSet,omitempty"`
}

func equal(a, b string) bool { return strings.EqualFold(a, b) }

func namespaceKey(name string) string { return strings.ToLower(name) }

// in reports whether the namespace is the one ref names, not one of the same
// name in another resource group.
func (d *namespaceData) in(ref driver.NamespaceRef) bool {
	return equal(d.Namespace.Subscription, ref.Subscription) && equal(d.Namespace.ResourceGroup, ref.ResourceGroup)
}

// CreateOrUpdateNamespace creates or replaces a namespace.
//
//cloudemu:operation arm
func (m *Mock) CreateOrUpdateNamespace(
	_ context.Context, ref driver.NamespaceRef, in driver.NamespaceInput,
) (*driver.Namespace, bool, error) {
	if err := validateAutoInflate(skuOf(in.SKU).Tier, in.Settings); err != nil {
		return nil, false, err
	}

	key := namespaceKey(ref.Name)
	now := m.opts.Clock.Now().UTC()

	var out driver.Namespace

	replace := func(d **namespaceData) error {
		if !(*d).in(ref) {
			return cerrors.New(cerrors.AlreadyExists,
				"Namespace name '"+ref.Name+"' is not available. The specified name is already in use.")
		}

		if err := checkLocationChange((*d).Namespace.Location, in.Location); err != nil {
			return err
		}

		if err := validateTierLimits(skuOf(in.SKU).Tier, (*d).Hubs); err != nil {
			return err
		}

		(*d).replace(in, now)
		out = (*d).Namespace.Clone()

		return nil
	}

	for {
		found, err := m.namespaces.Mutate(key, replace)
		if err != nil {
			return nil, false, err
		}

		if found {
			return &out, false, nil
		}

		// Another create or delete of the name can land in between; then the
		// next round sees it.
		fresh := newNamespace(ref, now)
		fresh.Namespace.Location = cmp.Or(in.Location, defaultLocation)
		fresh.replace(in, now)

		if out = fresh.Namespace.Clone(); m.namespaces.SetIfAbsent(key, fresh) {
			return &out, true, nil
		}
	}
}

func newNamespace(ref driver.NamespaceRef, now time.Time) *namespaceData {
	return &namespaceData{
		Namespace: driver.Namespace{
			Subscription:       ref.Subscription,
			ResourceGroup:      ref.ResourceGroup,
			Name:               ref.Name,
			ProvisioningState:  provisioningSucceeded,
			Status:             statusActive,
			ServiceBusEndpoint: "https://" + ref.Name + hostSuffix + ":443/",
			MetricID:           ref.Subscription + ":" + ref.Name,
			CreatedAt:          now,
		},
		Hubs:  map[string]*hubData{},
		Rules: map[string]ruleData{rootRuleName: newRule(rootRuleName, []string{"Listen", "Send", "Manage"})},
	}
}

// replace sets every field a write can change, a missing one to its default.
func (d *namespaceData) replace(in driver.NamespaceInput, now time.Time) {
	ns := &d.Namespace
	ns.Tags = maps.Clone(in.Tags)
	ns.SKU = skuOf(in.SKU)
	ns.Settings = in.Settings.Clone()
	ns.UpdatedAt = now

	// Azure reports 0 while auto-inflate is off; azurerm dereferences the
	// field on every read.
	if ns.Settings.MaximumThroughputUnits == nil {
		ns.Settings.MaximumThroughputUnits = new(int32)
	}
}

// checkLocationChange rejects moving an existing namespace: ARM sets a location
// only at create. "East US" and "eastus" are one location.
// https://github.com/Azure/azure-rest-api-specs/blob/main/specification/common-types/resource-management/v3/types.json
func checkLocationChange(from, to string) error {
	norm := func(l string) string { return strings.ToLower(strings.ReplaceAll(l, " ", "")) }
	if to == "" || norm(from) == norm(to) {
		return nil
	}

	return cerrors.NewReasonf(cerrors.FailedPrecondition, "InvalidResourceLocation",
		"The provided location '%s' is not the same as the existing resource location '%s'.", to, from)
}

// skuOf fills in what a request leaves out. Azure always reports a tier and a
// capacity.
func skuOf(in *driver.SKU) driver.SKU {
	out := driver.SKU{Name: defaultSKU, Tier: defaultSKU}
	if in != nil && in.Name != "" {
		out = in.Clone()
	}

	if out.Tier == "" {
		out.Tier = out.Name
	}

	if out.Capacity == nil {
		capacity := int32(defaultCapacity)
		out.Capacity = &capacity
	}

	return out
}

func validateAutoInflate(tier string, settings driver.NamespaceSettings) error {
	if enabled := settings.IsAutoInflateEnabled; enabled != nil && *enabled && !equal(tier, defaultSKU) {
		return cerrors.New(cerrors.InvalidArgument, "Auto-inflate is supported only on the Standard tier.")
	}

	if units := settings.MaximumThroughputUnits; units != nil && (*units < 0 || *units > maxThroughputUnits) {
		return cerrors.Newf(cerrors.InvalidArgument, "maximumThroughputUnits must be between 0 and %d.", maxThroughputUnits)
	}

	return nil
}

func validateTierLimits(tier string, hubs map[string]*hubData) error {
	if !equal(tier, "Basic") {
		return nil
	}

	if len(hubs) > maxHubsBasic {
		return cerrors.New(cerrors.InvalidArgument, "A Basic namespace supports at most 10 event hubs.")
	}

	for _, hub := range hubs {
		if len(hub.ConsumerGroups) > 1 {
			return cerrors.New(cerrors.InvalidArgument, "A Basic event hub supports only one consumer group.")
		}
	}

	return nil
}

// UpdateNamespace changes only the fields the input sets.
func (m *Mock) UpdateNamespace(
	_ context.Context, ref driver.NamespaceRef, in driver.NamespaceInput,
) (*driver.Namespace, error) {
	var out driver.Namespace

	err := m.mutateNamespace(ref, func(d *namespaceData) error {
		// Validate the merged tier and settings before committing any part of the patch.
		ns := d.Namespace

		if err := checkLocationChange(ns.Location, in.Location); err != nil {
			return err
		}

		if in.Tags != nil {
			ns.Tags = maps.Clone(in.Tags)
		}

		if in.SKU != nil {
			ns.SKU = skuOf(in.SKU)
		}

		mergeSettings(&ns.Settings, in.Settings.Clone())

		if err := validateAutoInflate(ns.SKU.Tier, ns.Settings); err != nil {
			return err
		}

		if err := validateTierLimits(ns.SKU.Tier, d.Hubs); err != nil {
			return err
		}

		ns.UpdatedAt = m.opts.Clock.Now().UTC()
		d.Namespace = ns
		out = ns.Clone()

		return nil
	})
	if err != nil {
		return nil, err
	}

	return &out, nil
}

func mergeSettings(dst *driver.NamespaceSettings, src driver.NamespaceSettings) {
	if src.IsAutoInflateEnabled != nil {
		dst.IsAutoInflateEnabled = src.IsAutoInflateEnabled
	}

	if src.MaximumThroughputUnits != nil {
		dst.MaximumThroughputUnits = src.MaximumThroughputUnits
	}

	if src.KafkaEnabled != nil {
		dst.KafkaEnabled = src.KafkaEnabled
	}

	if src.ZoneRedundant != nil {
		dst.ZoneRedundant = src.ZoneRedundant
	}

	if src.DisableLocalAuth != nil {
		dst.DisableLocalAuth = src.DisableLocalAuth
	}
}

// GetNamespace returns one namespace.
func (m *Mock) GetNamespace(_ context.Context, ref driver.NamespaceRef) (*driver.Namespace, error) {
	d, err := m.namespace(ref)
	if err != nil {
		return nil, err
	}

	out := d.Namespace.Clone()

	return &out, nil
}

// DeleteNamespace deletes a namespace with everything in it.
//
//cloudemu:operation arm
func (m *Mock) DeleteNamespace(ctx context.Context, ref driver.NamespaceRef) (_ bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, ref.Subscription, ref.ResourceGroup, "Microsoft.EventHub/namespaces", ref.Name)

	return m.deleteIf(namespaceKey(ref.Name), func(d *namespaceData) bool { return d.in(ref) }), nil
}

// deleteIf deletes the namespace at key when match accepts it, in one step.
func (m *Mock) deleteIf(key string, match func(*namespaceData) bool) bool {
	deleted := false

	m.namespaces.UpdateOrDelete(key, func(d *namespaceData) (*namespaceData, bool) {
		deleted = match(d)

		return d, !deleted
	})

	return deleted
}

// ListNamespaces returns a resource group's namespaces, or a subscription's
// when resourceGroup is empty.
func (m *Mock) ListNamespaces(_ context.Context, subscription, resourceGroup string) ([]driver.Namespace, error) {
	out := make([]driver.Namespace, 0)

	for _, d := range m.namespaces.SortedValues() {
		if !equal(d.Namespace.Subscription, subscription) {
			continue
		}

		if resourceGroup == "" || equal(d.Namespace.ResourceGroup, resourceGroup) {
			out = append(out, d.Namespace.Clone())
		}
	}

	return out, nil
}

// CheckNamespaceName reports whether a namespace name is free.
func (m *Mock) CheckNamespaceName(_ context.Context, name string) (bool, error) {
	return !m.namespaces.Has(namespaceKey(name)), nil
}

// Purge deletes every namespace of a resource group.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	for _, key := range m.namespaces.Keys() {
		m.deleteIf(key, func(d *namespaceData) bool {
			sc := scope.Scope{Subscription: d.Namespace.Subscription, ResourceGroup: d.Namespace.ResourceGroup}

			return sc.InResourceGroup(in.Subscription, in.ResourceGroup)
		})
	}

	return nil
}

// namespace returns the stored namespace ref names. It is shared and
// read-only.
func (m *Mock) namespace(ref driver.NamespaceRef) (*namespaceData, error) {
	d, ok := m.namespaces.Get(namespaceKey(ref.Name))
	if !ok || !d.in(ref) {
		return nil, namespaceNotFound(ref.Name)
	}

	return d, nil
}

// mutateNamespace edits a namespace atomically; the edit is dropped when fn
// fails.
func (m *Mock) mutateNamespace(ref driver.NamespaceRef, fn func(*namespaceData) error) error {
	found, err := m.namespaces.Mutate(namespaceKey(ref.Name), func(d **namespaceData) error {
		if !(*d).in(ref) {
			return namespaceNotFound(ref.Name)
		}

		return fn(*d)
	})
	if !found {
		return namespaceNotFound(ref.Name)
	}

	return err
}

func namespaceNotFound(name string) error {
	return cerrors.New(cerrors.NotFound, "namespace not found: "+name)
}
