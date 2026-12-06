package azure

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/providers/azure/virtualmachines"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
)

const computeProvider = "Microsoft.Compute"

// computePlacementDiscovery projects proximity placement groups and disk
// encryption sets into the cross-service inventory so they surface in Resource
// Graph / `az resource list`. Both are Azure-only, so they ride the generic
// GenericResources projection.
type computePlacementDiscovery struct{ m *virtualmachines.Mock }

func (d computePlacementDiscovery) DiscoverResources(
	ctx context.Context,
) ([]resourcediscovery.DiscoveredResource, error) {
	ppgs, err := d.m.AllProximityPlacementGroups(ctx)
	if err != nil {
		return nil, err
	}

	dess, err := d.m.AllDiskEncryptionSets(ctx)
	if err != nil {
		return nil, err
	}

	out := make([]resourcediscovery.DiscoveredResource, 0, len(ppgs)+len(dess))

	for i := range ppgs {
		p := &ppgs[i]

		out = append(out, resourcediscovery.DiscoveredResource{
			Service: resourcediscovery.ServiceCompute,
			Type:    resourcediscovery.TypeProximityPlacementGroup,
			ID:      p.Name,
			ARN:     idgen.AzureID(p.Subscription, p.ResourceGroup, computeProvider, "proximityPlacementGroups", p.Name),
			Region:  p.Location,
			Tags:    p.Tags,
			Attrs: resourcediscovery.Attributes{
				Properties: map[string]any{"proximityPlacementGroupType": p.Type},
			},
		})
	}

	for i := range dess {
		s := &dess[i]

		out = append(out, resourcediscovery.DiscoveredResource{
			Service: resourcediscovery.ServiceCompute,
			Type:    resourcediscovery.TypeDiskEncryptionSet,
			ID:      s.Name,
			ARN:     idgen.AzureID(s.Subscription, s.ResourceGroup, computeProvider, "diskEncryptionSets", s.Name),
			Region:  s.Location,
			Tags:    s.Tags,
			Attrs: resourcediscovery.Attributes{
				Properties: map[string]any{"encryptionType": s.EncryptionType},
			},
		})
	}

	return out, nil
}
