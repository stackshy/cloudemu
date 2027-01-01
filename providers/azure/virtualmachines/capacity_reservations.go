package virtualmachines

import (
	"context"
	"maps"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

var _ driver.AzureCapacityReservations = (*Mock)(nil)

// reservationFaultDomains is the fault domain count a capacity reservation
// reports for the VM size it holds.
const reservationFaultDomains = 3

func cloneReservationGroup(in *driver.AzureCapacityReservationGroup) driver.AzureCapacityReservationGroup {
	out := *in
	out.Tags = maps.Clone(in.Tags)
	out.Zones = slices.Clone(in.Zones)
	out.SharedSubscriptionIDs = slices.Clone(in.SharedSubscriptionIDs)

	return out
}

func cloneReservation(in *driver.AzureCapacityReservation) driver.AzureCapacityReservation {
	out := *in
	out.Tags = maps.Clone(in.Tags)
	out.Zones = slices.Clone(in.Zones)

	return out
}

// PutCapacityReservationGroup creates or replaces a capacity reservation
// group. The zones are fixed at creation.
//
//nolint:gocritic // group mirrors the interface's by-value request payload.
func (m *Mock) PutCapacityReservationGroup(
	_ context.Context, group driver.AzureCapacityReservationGroup,
) (*driver.AzureCapacityReservationGroup, error) {
	if err := requireLocation(group.Location); err != nil {
		return nil, err
	}

	key := scopedKey(group.Subscription, group.ResourceGroup, group.Name)

	m.treeMu.Lock()
	defer m.treeMu.Unlock()

	if cur, ok := m.reservationGroups.Get(key); ok && !sameZones(cur.Zones, group.Zones) {
		return nil, cerrors.Newf(cerrors.InvalidArgument, errPropertyChangeNotAllowed, propZones)
	}

	stored := cloneReservationGroup(&group)
	m.reservationGroups.Set(key, &stored)

	out := cloneReservationGroup(&stored)

	return &out, nil
}

// GetCapacityReservationGroup returns one group.
func (m *Mock) GetCapacityReservationGroup(
	_ context.Context, subscription, resourceGroup, name string,
) (*driver.AzureCapacityReservationGroup, error) {
	g, ok := m.reservationGroups.Get(scopedKey(subscription, resourceGroup, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound,
			"The Resource 'Microsoft.Compute/capacityReservationGroups/%s' under resource group '%s' was not found.",
			name, resourceGroup)
	}

	out := cloneReservationGroup(g)

	return &out, nil
}

// ListCapacityReservationGroups lists the groups of a subscription,
// optionally narrowed to one resource group.
func (m *Mock) ListCapacityReservationGroups(
	_ context.Context, subscription, resourceGroup string,
) ([]driver.AzureCapacityReservationGroup, error) {
	return sortedClones(m.reservationGroups.All(), cloneReservationGroup, func(g *driver.AzureCapacityReservationGroup) bool {
		return inScope(g.Subscription, g.ResourceGroup, subscription, resourceGroup)
	}), nil
}

// DeleteCapacityReservationGroup removes a group that holds no reservations.
func (m *Mock) DeleteCapacityReservationGroup(ctx context.Context, subscription, resourceGroup, name string) (err error) {
	defer m.Extensions().Deleted(ctx, &err, subscription, resourceGroup, "Microsoft.Compute/capacityReservationGroups", name)

	key := scopedKey(subscription, resourceGroup, name)

	m.treeMu.Lock()
	defer m.treeMu.Unlock()

	if _, ok := m.reservationGroups.Get(key); !ok {
		return cerrors.Newf(cerrors.NotFound, "capacity reservation group %q not found", name)
	}

	if len(m.reservationsOf(subscription, resourceGroup, name)) > 0 {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"Capacity reservation group '%s' cannot be deleted because it contains capacity reservations. "+
				"Delete the capacity reservations first.", name)
	}

	m.reservationGroups.Delete(key)

	return nil
}

func (m *Mock) reservationsOf(subscription, resourceGroup, group string) []driver.AzureCapacityReservation {
	return sortedClones(m.capacityReservations.All(), cloneReservation, func(r *driver.AzureCapacityReservation) bool {
		return inScope(r.Subscription, r.ResourceGroup, subscription, resourceGroup) && strings.EqualFold(r.Group, group)
	})
}

// PutCapacityReservation creates or replaces a reservation in an existing
// group. The reservation sits in the group's location and, for a zonal group,
// in exactly one of its zones. The SKU and zone are fixed at creation.
//
//cloudemu:operation arm
//nolint:gocritic // res mirrors the interface's by-value request payload.
func (m *Mock) PutCapacityReservation(
	_ context.Context, res driver.AzureCapacityReservation,
) (*driver.AzureCapacityReservation, error) {
	if err := requireLocation(res.Location); err != nil {
		return nil, err
	}

	m.treeMu.Lock()
	defer m.treeMu.Unlock()

	group, ok := m.reservationGroups.Get(scopedKey(res.Subscription, res.ResourceGroup, res.Group))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound,
			"The parent resource 'Microsoft.Compute/capacityReservationGroups/%s' under resource group '%s' was not found.",
			res.Group, res.ResourceGroup)
	}

	if err := validateReservation(&res, group); err != nil {
		return nil, err
	}

	key := childKey(res.Subscription, res.ResourceGroup, res.Group, res.Name)
	now := m.opts.Clock.Now().UTC().Format(armTimeLayout)

	if cur, exists := m.capacityReservations.Get(key); exists {
		if !strings.EqualFold(cur.SKUName, res.SKUName) {
			return nil, cerrors.Newf(cerrors.InvalidArgument, errPropertyChangeNotAllowed, "sku.name")
		}

		if !sameZones(cur.Zones, res.Zones) {
			return nil, cerrors.Newf(cerrors.InvalidArgument, errPropertyChangeNotAllowed, propZones)
		}

		res.ReservationID, res.TimeCreated = cur.ReservationID, cur.TimeCreated
	} else {
		res.ReservationID, res.TimeCreated = idgen.UUID(), now
	}

	res.ProvisioningTime = now
	res.PlatformFaultDomainCount = reservationFaultDomains

	stored := cloneReservation(&res)
	m.capacityReservations.Set(key, &stored)

	out := cloneReservation(&stored)

	return &out, nil
}

func validateReservation(res *driver.AzureCapacityReservation, group *driver.AzureCapacityReservationGroup) error {
	if res.Location != "" && !sameLocation(res.Location, group.Location) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"The capacity reservation location '%s' must match the capacity reservation group location '%s'.",
			res.Location, group.Location)
	}

	res.Location = group.Location

	if res.SKUName == "" {
		return cerrors.New(cerrors.InvalidArgument, "Required parameter 'sku.name' is missing (null).")
	}

	if res.Capacity < 0 {
		return cerrors.Newf(cerrors.InvalidArgument, "The value %d of parameter 'sku.capacity' is not valid.", res.Capacity)
	}

	return checkReservationZone(res, group)
}

// checkReservationZone applies the zone rules: a zonal group needs exactly one
// of its zones on each reservation, a regional group accepts none.
func checkReservationZone(res *driver.AzureCapacityReservation, group *driver.AzureCapacityReservationGroup) error {
	switch {
	case len(res.Zones) > 1:
		return cerrors.New(cerrors.InvalidArgument, "A capacity reservation can be in only one availability zone.")
	case len(group.Zones) == 0 && len(res.Zones) == 1:
		return cerrors.Newf(cerrors.InvalidArgument,
			"The capacity reservation group '%s' is not zonal, so the capacity reservation cannot specify a zone.", group.Name)
	case len(group.Zones) > 0 && len(res.Zones) == 0:
		return cerrors.Newf(cerrors.InvalidArgument,
			"The capacity reservation group '%s' is zonal, so the capacity reservation must specify one of its zones %v.",
			group.Name, group.Zones)
	case len(res.Zones) == 1 && !slices.Contains(group.Zones, res.Zones[0]):
		return cerrors.Newf(cerrors.InvalidArgument,
			"The zone '%s' is not one of the zones %v of capacity reservation group '%s'.", res.Zones[0], group.Zones, group.Name)
	}

	return nil
}

// GetCapacityReservation returns one reservation.
func (m *Mock) GetCapacityReservation(
	_ context.Context, subscription, resourceGroup, group, name string,
) (*driver.AzureCapacityReservation, error) {
	r, ok := m.capacityReservations.Get(childKey(subscription, resourceGroup, group, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound,
			"The Resource 'Microsoft.Compute/capacityReservationGroups/%s/capacityReservations/%s' "+
				"under resource group '%s' was not found.", group, name, resourceGroup)
	}

	out := cloneReservation(r)

	return &out, nil
}

// ListCapacityReservations lists the reservations of a group, which must
// exist.
func (m *Mock) ListCapacityReservations(
	ctx context.Context, subscription, resourceGroup, group string,
) ([]driver.AzureCapacityReservation, error) {
	if _, err := m.GetCapacityReservationGroup(ctx, subscription, resourceGroup, group); err != nil {
		return nil, err
	}

	return m.reservationsOf(subscription, resourceGroup, group), nil
}

// DeleteCapacityReservation removes a reservation.
//
//cloudemu:operation arm
func (m *Mock) DeleteCapacityReservation(ctx context.Context, subscription, resourceGroup, group, name string) (err error) {
	defer m.Extensions().Deleted(ctx, &err, subscription, resourceGroup, "Microsoft.Compute/capacityReservationGroups/capacityReservations",
		group, name)

	m.treeMu.Lock()
	defer m.treeMu.Unlock()

	if !m.capacityReservations.Delete(childKey(subscription, resourceGroup, group, name)) {
		return cerrors.Newf(cerrors.NotFound, "capacity reservation %q not found", name)
	}

	return nil
}

// AllCapacityReservationGroups lists every group across subscriptions, for
// the cross-service inventory.
func (m *Mock) AllCapacityReservationGroups(_ context.Context) ([]driver.AzureCapacityReservationGroup, error) {
	return sortedClones(m.reservationGroups.All(), cloneReservationGroup, nil), nil
}

// AllCapacityReservations lists every reservation across subscriptions, for
// the cross-service inventory.
func (m *Mock) AllCapacityReservations(_ context.Context) ([]driver.AzureCapacityReservation, error) {
	return sortedClones(m.capacityReservations.All(), cloneReservation, nil), nil
}
