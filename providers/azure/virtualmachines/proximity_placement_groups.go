package virtualmachines

import (
	"context"
	"maps"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

var _ driver.AzureProximityPlacementGroups = (*Mock)(nil)

// Proximity placement group types real Azure accepts.
const (
	ppgTypeStandard = "Standard"
	ppgTypeUltra    = "Ultra"
)

// scopedKey keys a resource by subscription, resource group and name; names
// are unique per resource group and case-insensitive.
func scopedKey(subscription, resourceGroup, name string) string {
	return strings.ToLower(subscription + "/" + resourceGroup + "/" + name)
}

func clonePPG(in *driver.AzureProximityPlacementGroup) driver.AzureProximityPlacementGroup {
	out := *in
	out.Tags = maps.Clone(in.Tags)
	out.Zones = slices.Clone(in.Zones)
	out.VMSizes = slices.Clone(in.VMSizes)

	return out
}

// PutProximityPlacementGroup creates or replaces a proximity placement group.
// An empty type defaults to Standard.
//
//nolint:gocritic // ppg mirrors the interface's by-value request payload.
func (m *Mock) PutProximityPlacementGroup(
	_ context.Context, ppg driver.AzureProximityPlacementGroup,
) (*driver.AzureProximityPlacementGroup, error) {
	if err := requireLocation(ppg.Location); err != nil {
		return nil, err
	}

	if ppg.Type == "" {
		ppg.Type = ppgTypeStandard
	}

	if ppg.Type != ppgTypeStandard && ppg.Type != ppgTypeUltra {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"proximityPlacementGroupType %q is invalid; the values are %s and %s", ppg.Type, ppgTypeStandard, ppgTypeUltra)
	}

	stored := clonePPG(&ppg)
	m.proximityPlacementGroups.Set(scopedKey(ppg.Subscription, ppg.ResourceGroup, ppg.Name), &stored)

	out := clonePPG(&stored)

	return &out, nil
}

// GetProximityPlacementGroup returns one proximity placement group.
func (m *Mock) GetProximityPlacementGroup(
	_ context.Context, subscription, resourceGroup, name string,
) (*driver.AzureProximityPlacementGroup, error) {
	ppg, ok := m.proximityPlacementGroups.Get(scopedKey(subscription, resourceGroup, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "proximity placement group %q not found", name)
	}

	out := clonePPG(ppg)

	return &out, nil
}

// ListProximityPlacementGroups lists the groups of a subscription, optionally
// narrowed to one resource group.
func (m *Mock) ListProximityPlacementGroups(
	_ context.Context, subscription, resourceGroup string,
) ([]driver.AzureProximityPlacementGroup, error) {
	return sortedClones(m.proximityPlacementGroups.All(), clonePPG, func(p *driver.AzureProximityPlacementGroup) bool {
		return inScope(p.Subscription, p.ResourceGroup, subscription, resourceGroup)
	}), nil
}

// inScope reports whether a record in recordedSub/recordedRG falls under the
// subscription and optional resource group of a list call.
func inScope(recordedSub, recordedRG, subscription, resourceGroup string) bool {
	return strings.EqualFold(recordedSub, subscription) &&
		(resourceGroup == "" || strings.EqualFold(recordedRG, resourceGroup))
}

// sortedClones returns clones of the stored records that keep accepts (all of
// them when keep is nil), ordered by store key so list responses are stable.
func sortedClones[T any](all map[string]*T, clone func(*T) T, keep func(*T) bool) []T {
	out := make([]T, 0, len(all))

	for _, k := range slices.Sorted(maps.Keys(all)) {
		if keep == nil || keep(all[k]) {
			out = append(out, clone(all[k]))
		}
	}

	return out
}

// DeleteProximityPlacementGroup removes a proximity placement group.
func (m *Mock) DeleteProximityPlacementGroup(ctx context.Context, subscription, resourceGroup, name string) (err error) {
	defer m.Extensions().Deleted(ctx, &err, subscription, resourceGroup, "Microsoft.Compute/proximityPlacementGroups", name)

	if err := m.checkPlacementGroupUnused(subscription, resourceGroup, name); err != nil {
		return err
	}

	if !m.proximityPlacementGroups.Delete(scopedKey(subscription, resourceGroup, name)) {
		return cerrors.Newf(cerrors.NotFound, "proximity placement group %q not found", name)
	}

	return nil
}

// AllProximityPlacementGroups lists every group across subscriptions, for the
// cross-service inventory.
func (m *Mock) AllProximityPlacementGroups(_ context.Context) ([]driver.AzureProximityPlacementGroup, error) {
	return sortedClones(m.proximityPlacementGroups.All(), clonePPG, nil), nil
}
