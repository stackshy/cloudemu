package virtualmachines

import (
	"context"
	"maps"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	subdriver "github.com/stackshy/cloudemu/v2/services/subscriptions/driver"
)

var _ driver.AzureAvailabilitySets = (*Mock)(nil)

const (
	providerCompute             = "Microsoft.Compute"
	typeAvailabilitySets        = "availabilitySets"
	typeProximityPlacementGroup = "proximityPlacementGroups"

	// The tags that record where a VM was placed.
	availabilitySetTag = "cloudemu:availabilitySet"
	ppgTag             = "cloudemu:proximityPlacementGroup"
)

// Availability set domain limits real Azure enforces.
const (
	maxFaultDomains  = 3
	maxUpdateDomains = 20
)

// availabilitySetKey keys a set by subscription, resource group and name;
// names are unique per resource group and case-insensitive.
func availabilitySetKey(subscription, resourceGroup, name string) string {
	return strings.ToLower(subscription + "/" + resourceGroup + "/" + name)
}

// PutAvailabilitySet creates or replaces an availability set.
//
//nolint:gocritic // set mirrors the interface's by-value request payload.
func (m *Mock) PutAvailabilitySet(
	_ context.Context, set driver.AzureAvailabilitySet,
) (*driver.AzureAvailabilitySet, error) {
	key := availabilitySetKey(set.Subscription, set.ResourceGroup, set.Name)
	if err := m.checkAvailabilitySetChange(key, &set); err != nil {
		return nil, err
	}

	if set.PlatformFaultDomainCount < 1 || set.PlatformFaultDomainCount > maxFaultDomains {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"platformFaultDomainCount %d is out of range 1-%d", set.PlatformFaultDomainCount, maxFaultDomains)
	}

	if set.PlatformUpdateDomainCount < 1 || set.PlatformUpdateDomainCount > maxUpdateDomains {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"platformUpdateDomainCount %d is out of range 1-%d", set.PlatformUpdateDomainCount, maxUpdateDomains)
	}

	stored := set
	stored.Tags = maps.Clone(set.Tags)
	m.availabilitySets.Set(key, &stored)

	out := stored
	out.Tags = maps.Clone(stored.Tags)

	return &out, nil
}

// checkAvailabilitySetChange checks a new set for a region, and one that exists
// for its domain counts, which are fixed at create.
func (m *Mock) checkAvailabilitySetChange(key string, set *driver.AzureAvailabilitySet) error {
	cur, exists := m.availabilitySets.Get(key)
	if !exists {
		if err := requireLocation(set.Location); err != nil {
			return err
		}
	} else if set.PlatformFaultDomainCount != cur.PlatformFaultDomainCount ||
		set.PlatformUpdateDomainCount != cur.PlatformUpdateDomainCount {
		return cerrors.NewReason(cerrors.FailedPrecondition, driver.AzureReasonPropertyChangeNotAllowed,
			"Changing property 'platformFaultDomainCount' or 'platformUpdateDomainCount' is not allowed.")
	}

	return m.checkPlacementGroup(set.ProximityPlacementGroupID, set.Location)
}

// GetAvailabilitySet returns one availability set.
func (m *Mock) GetAvailabilitySet(
	_ context.Context, subscription, resourceGroup, name string,
) (*driver.AzureAvailabilitySet, error) {
	set, ok := m.availabilitySets.Get(availabilitySetKey(subscription, resourceGroup, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "availability set %q not found", name)
	}

	out := *set
	out.Tags = maps.Clone(set.Tags)

	return &out, nil
}

// ListAvailabilitySets lists the sets of a subscription, optionally narrowed
// to one resource group.
func (m *Mock) ListAvailabilitySets(
	_ context.Context, subscription, resourceGroup string,
) ([]driver.AzureAvailabilitySet, error) {
	all := m.availabilitySets.All()
	keys := slices.Sorted(maps.Keys(all))
	out := make([]driver.AzureAvailabilitySet, 0, len(keys))

	for _, k := range keys {
		set := all[k]
		if !strings.EqualFold(set.Subscription, subscription) ||
			(resourceGroup != "" && !strings.EqualFold(set.ResourceGroup, resourceGroup)) {
			continue
		}

		cp := *set
		cp.Tags = maps.Clone(set.Tags)
		out = append(out, cp)
	}

	return out, nil
}

// DeleteAvailabilitySet removes an availability set.
func (m *Mock) DeleteAvailabilitySet(ctx context.Context, subscription, resourceGroup, name string) (err error) {
	defer m.Extensions().Deleted(ctx, &err, subscription, resourceGroup, "Microsoft.Compute/availabilitySets", name)

	if err := m.checkAvailabilitySetUnused(subscription, resourceGroup, name); err != nil {
		return err
	}

	if !m.availabilitySets.Delete(availabilitySetKey(subscription, resourceGroup, name)) {
		return cerrors.Newf(cerrors.NotFound, "availability set %q not found", name)
	}

	return nil
}

// checkPlacement checks the availability set and the proximity placement group
// a VM names.
func (m *Mock) checkPlacement(cfg *driver.InstanceConfig) error {
	if err := m.checkAvailabilitySet(cfg); err != nil {
		return err
	}

	return m.checkPlacementGroup(cfg.Tags[ppgTag], cfg.Region)
}

// checkAvailabilitySet checks that the set exists in the resource group and the
// region of the VM.
func (m *Mock) checkAvailabilitySet(cfg *driver.InstanceConfig) error {
	id := cfg.Tags[availabilitySetTag]
	if id == "" {
		return nil
	}

	ref, ok := netdriver.ParseAzureResourceID(id)
	if !ok {
		return cerrors.Newf(cerrors.InvalidArgument, "Availability set id '%s' is malformed.", id)
	}

	set, ok := m.availabilitySets.Get(availabilitySetKey(ref.Subscription, ref.ResourceGroup, ref.Name))
	if !ok {
		return cerrors.NewReasonf(cerrors.NotFound, driver.AzureReasonNotFound, "The Resource '%s' was not found.", id)
	}

	if !strings.EqualFold(ref.Subscription, cfg.Tags[subTag]) || !strings.EqualFold(ref.ResourceGroup, cfg.ResourceGroup) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Availability set '%s' must be in the same resource group as virtual machine '%s'.", id, cfg.Tags[armNameTag])
	}

	if cfg.Region != "" && !strings.EqualFold(set.Location, cfg.Region) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Availability set '%s' is in location '%s', which differs from virtual machine location '%s'.", id, set.Location, cfg.Region)
	}

	return nil
}

// checkPlacementGroup checks that the proximity placement group exists in the
// region of the resource that names it.
func (m *Mock) checkPlacementGroup(id, location string) error {
	if id == "" {
		return nil
	}

	ref, ok := netdriver.ParseAzureResourceID(id)
	if !ok || !strings.EqualFold(ref.Type, typeProximityPlacementGroup) {
		return cerrors.Newf(cerrors.InvalidArgument, "Proximity placement group id '%s' is malformed.", id)
	}

	ppg, ok := m.proximityPlacementGroups.Get(scopedKey(ref.Subscription, ref.ResourceGroup, ref.Name))
	if !ok {
		return cerrors.Newf(cerrors.NotFound,
			"The Resource 'Microsoft.Compute/proximityPlacementGroups/%s' under resource group '%s' was not found.",
			ref.Name, ref.ResourceGroup)
	}

	if location != "" && subdriver.NormalizeLocation(ppg.Location) != subdriver.NormalizeLocation(location) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Proximity placement group '%s' is in location '%s', which differs from the resource location '%s'.", id, ppg.Location, location)
	}

	return nil
}

// checkSameAvailabilitySet refuses to move a VM to another availability set. A
// config without tags leaves the placement alone.
func checkSameAvailabilitySet(inst *instanceData, cfg *driver.InstanceConfig) error {
	if cfg.Tags == nil || strings.EqualFold(inst.Tags[availabilitySetTag], cfg.Tags[availabilitySetTag]) {
		return nil
	}

	return cerrors.NewReason(cerrors.FailedPrecondition, driver.AzureReasonPropertyChangeNotAllowed,
		"Changing property 'availabilitySet.id' is not allowed.")
}

// hasInstances reports whether a VM records the id in the tag.
func (m *Mock) hasInstances(tag, id string) bool {
	for _, inst := range m.instances.SortedValues() {
		if inst.State != driver.StateTerminated && strings.EqualFold(inst.Tags[tag], id) {
			return true
		}
	}

	return false
}

func (m *Mock) checkAvailabilitySetUnused(subscription, resourceGroup, name string) error {
	if !m.hasInstances(availabilitySetTag, idgen.AzureID(subscription, resourceGroup, providerCompute, typeAvailabilitySets, name)) {
		return nil
	}

	return cerrors.NewReasonf(cerrors.FailedPrecondition, driver.AzureReasonOperationNotAllowed,
		"Availability Set '%s' cannot be deleted. Before deleting an Availability Set please ensure that it does not contain any VM.", name)
}

func (m *Mock) checkPlacementGroupUnused(subscription, resourceGroup, name string) error {
	id := idgen.AzureID(subscription, resourceGroup, providerCompute, typeProximityPlacementGroup, name)
	used := m.hasInstances(ppgTag, id)

	for _, set := range m.availabilitySets.SortedValues() {
		used = used || (strings.EqualFold(set.Subscription, subscription) && strings.EqualFold(set.ProximityPlacementGroupID, id))
	}

	if !used {
		return nil
	}

	return cerrors.NewReasonf(cerrors.FailedPrecondition, driver.AzureReasonOperationNotAllowed,
		"Proximity Placement Group '%s' cannot be deleted because it is in use by "+
			"virtual machines or availability sets. Remove them from the group first.", name)
}
