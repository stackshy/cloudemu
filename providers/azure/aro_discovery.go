package azure

import (
	"context"

	"github.com/stackshy/cloudemu/v2/providers/azure/aro"
	"github.com/stackshy/cloudemu/v2/services/aro/driver"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
)

// aroDiscovery projects Azure Red Hat OpenShift clusters
// (Microsoft.RedHatOpenShift/openShiftClusters) into the cross-service
// inventory, so they appear in az resource list, Resource Graph, Cost
// Management and exportTemplate next to AKS clusters in the same group.
type aroDiscovery struct{ m *aro.Mock }

func (d aroDiscovery) DiscoverResources(ctx context.Context) ([]resourcediscovery.DiscoveredResource, error) {
	return projectDiscovery(d.m.ListAllClusters(ctx), func(c *driver.OpenShiftCluster) resourcediscovery.DiscoveredResource {
		props := map[string]any{"provisioningState": c.ProvisioningState}
		if c.Version != "" {
			props["clusterProfile"] = map[string]any{"version": c.Version}
		}

		return resourcediscovery.DiscoveredResource{
			Service: resourcediscovery.ServiceOpenShift,
			Type:    resourcediscovery.TypeOpenShiftCluster,
			ID:      c.Name,
			ARN:     c.ID,
			Region:  c.Location,
			Tags:    c.Tags,
			Attrs:   resourcediscovery.Attributes{Properties: props},
		}
	}), nil
}
