package vpc

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// Route target type constants.
const (
	RouteTargetLocal = "local"
)

type routeTableData struct {
	ID     string
	VPCID  string
	Routes []driver.Route
	Tags   map[string]string
}

// CreateRouteTable creates a route for the specified VPC network.
func (m *Mock) CreateRouteTable(
	_ context.Context, cfg driver.RouteTableConfig,
) (*driver.RouteTable, error) {
	if cfg.VPCID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "VPC ID is required")
	}

	v, ok := m.vpcs.Get(cfg.VPCID)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "VPC %q not found", cfg.VPCID)
	}

	id := idgen.GCPID(m.opts.ProjectID, "routes", idgen.GenerateID("route-"))
	localRoute := driver.Route{
		DestinationCIDR: v.CIDRBlock,
		TargetID:        RouteTargetLocal,
		TargetType:      RouteTargetLocal,
		State:           "active",
	}

	rt := &routeTableData{
		ID:     id,
		VPCID:  cfg.VPCID,
		Routes: []driver.Route{localRoute},
		Tags:   copyTags(cfg.Tags),
	}
	m.routeTables.Set(id, rt)

	info := toRouteTableInfo(rt)

	return &info, nil
}

// DeleteRouteTable deletes the route table with the given ID.
func (m *Mock) DeleteRouteTable(_ context.Context, id string) error {
	if !m.routeTables.Delete(id) {
		return cerrors.Newf(cerrors.NotFound, "route %q not found", id)
	}

	return nil
}

// DescribeRouteTables returns route tables matching the given IDs, or all if empty.
func (m *Mock) DescribeRouteTables(_ context.Context, ids []string) ([]driver.RouteTable, error) {
	return describeResources(m.routeTables, ids, toRouteTableInfo), nil
}

// CreateRoute adds a route to the specified route table.
func (m *Mock) CreateRoute(
	_ context.Context, routeTableID, destinationCIDR, targetID, targetType string,
) error {
	found, err := m.routeTables.Mutate(routeTableID, func(p **routeTableData) error {
		rt := *p

		for _, r := range rt.Routes {
			if r.DestinationCIDR == destinationCIDR {
				return cerrors.Newf(cerrors.AlreadyExists,
					"route for %q already exists in route table %q", destinationCIDR, routeTableID)
			}
		}

		rt.Routes = append(rt.Routes, driver.Route{
			DestinationCIDR: destinationCIDR,
			TargetID:        targetID,
			TargetType:      targetType,
			State:           "active",
		})

		return nil
	})
	if !found {
		return cerrors.Newf(cerrors.NotFound, "route %q not found", routeTableID)
	}

	return err
}

// DeleteRoute removes a route from the specified route table.
func (m *Mock) DeleteRoute(_ context.Context, routeTableID, destinationCIDR string) error {
	found, err := m.routeTables.Mutate(routeTableID, func(p **routeTableData) error {
		rt := *p

		for i, r := range rt.Routes {
			if r.DestinationCIDR == destinationCIDR {
				rt.Routes = append(rt.Routes[:i], rt.Routes[i+1:]...)
				return nil
			}
		}

		return cerrors.Newf(cerrors.NotFound, "route %q not found in route table %q",
			destinationCIDR, routeTableID)
	})
	if !found {
		return cerrors.Newf(cerrors.NotFound, "route %q not found", routeTableID)
	}

	return err
}

func toRouteTableInfo(rt *routeTableData) driver.RouteTable {
	routes := make([]driver.Route, len(rt.Routes))
	copy(routes, rt.Routes)

	return driver.RouteTable{
		ID:     rt.ID,
		VPCID:  rt.VPCID,
		Routes: routes,
		Tags:   copyTags(rt.Tags),
	}
}
