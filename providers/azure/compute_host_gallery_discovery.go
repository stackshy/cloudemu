package azure

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/providers/azure/virtualmachines"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
)

// computeHostGalleryDiscovery projects dedicated host groups and hosts,
// capacity reservation groups and reservations, and Compute Gallery
// galleries, image definitions and image versions into the cross-service
// inventory so they surface in Resource Graph and `az resource list`.
type computeHostGalleryDiscovery struct{ m *virtualmachines.Mock }

// computeRow is the part of an inventory row every resource here fills in.
type computeRow struct {
	typ, sub, rg, armType, name, location string
	tags                                  map[string]string
}

func (r *computeRow) resource() resourcediscovery.DiscoveredResource {
	return resourcediscovery.DiscoveredResource{
		Service: resourcediscovery.ServiceCompute,
		Type:    r.typ,
		ID:      r.name,
		ARN:     idgen.AzureID(r.sub, r.rg, computeProvider, r.armType, r.name),
		Region:  r.location,
		Tags:    r.tags,
	}
}

func (d computeHostGalleryDiscovery) DiscoverResources(
	ctx context.Context,
) ([]resourcediscovery.DiscoveredResource, error) {
	m := d.m
	collectors := []func(context.Context) ([]computeRow, error){
		rowsOf(m.AllDedicatedHostGroups, func(g *driver.AzureDedicatedHostGroup) computeRow {
			return computeRow{resourcediscovery.TypeDedicatedHostGroup, g.Subscription, g.ResourceGroup,
				"hostGroups", g.Name, g.Location, g.Tags}
		}),
		rowsOf(m.AllDedicatedHosts, func(h *driver.AzureDedicatedHost) computeRow {
			return computeRow{resourcediscovery.TypeDedicatedHost, h.Subscription, h.ResourceGroup,
				"hostGroups/" + h.HostGroup + "/hosts", h.Name, h.Location, h.Tags}
		}),
		rowsOf(m.AllCapacityReservationGroups, func(g *driver.AzureCapacityReservationGroup) computeRow {
			return computeRow{resourcediscovery.TypeCapacityReservationGroup, g.Subscription, g.ResourceGroup,
				"capacityReservationGroups", g.Name, g.Location, g.Tags}
		}),
		rowsOf(m.AllCapacityReservations, func(r *driver.AzureCapacityReservation) computeRow {
			return computeRow{resourcediscovery.TypeCapacityReservation, r.Subscription, r.ResourceGroup,
				"capacityReservationGroups/" + r.Group + "/capacityReservations", r.Name, r.Location, r.Tags}
		}),
		rowsOf(m.AllGalleries, func(g *driver.AzureGallery) computeRow {
			return computeRow{resourcediscovery.TypeGallery, g.Subscription, g.ResourceGroup,
				"galleries", g.Name, g.Location, g.Tags}
		}),
		rowsOf(m.AllGalleryImages, func(img *driver.AzureGalleryImage) computeRow {
			return computeRow{resourcediscovery.TypeGalleryImage, img.Subscription, img.ResourceGroup,
				"galleries/" + img.Gallery + "/images", img.Name, img.Location, img.Tags}
		}),
		rowsOf(m.AllGalleryImageVersions, func(v *driver.AzureGalleryImageVersion) computeRow {
			return computeRow{resourcediscovery.TypeGalleryImageVersion, v.Subscription, v.ResourceGroup,
				"galleries/" + v.Gallery + "/images/" + v.Image + "/versions", v.Name, v.Location, v.Tags}
		}),
	}

	var out []resourcediscovery.DiscoveredResource

	for _, collect := range collectors {
		rows, err := collect(ctx)
		if err != nil {
			return nil, err
		}

		for i := range rows {
			out = append(out, rows[i].resource())
		}
	}

	return out, nil
}

// rowsOf turns a list function and a row mapper into a row collector.
func rowsOf[T any](
	list func(context.Context) ([]T, error), row func(*T) computeRow,
) func(context.Context) ([]computeRow, error) {
	return func(ctx context.Context) ([]computeRow, error) {
		items, err := list(ctx)
		if err != nil {
			return nil, err
		}

		rows := make([]computeRow, 0, len(items))
		for i := range items {
			rows = append(rows, row(&items[i]))
		}

		return rows, nil
	}
}
