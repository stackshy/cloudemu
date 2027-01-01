package vnet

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

	// Subscription is the subscription of the resource group.
	Subscription string
}

// CreateRouteTable creates a route table for the specified VNet.
//
//cloudemu:operation arm
func (m *Mock) CreateRouteTable(ctx context.Context, cfg driver.RouteTableConfig) (*driver.RouteTable, error) {
	if cfg.VPCID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "VNet ID is required")
	}

	v, ok := m.vpcs.Get(cfg.VPCID)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "vnet %q not found", cfg.VPCID)
	}

	id := idgen.GenerateID("rt-")
	localRoute := driver.Route{
		DestinationCIDR: v.CIDRBlock,
		TargetID:        RouteTargetLocal,
		TargetType:      RouteTargetLocal,
		State:           "active",
	}

	rt := &routeTableData{
		Subscription: m.newSub(ctx),
		ID:           id,
		VPCID:        cfg.VPCID,
		Routes:       []driver.Route{localRoute},
		Tags:         copyTags(cfg.Tags),
	}
	m.routeTables.Set(id, rt)

	info := toRouteTableInfo(rt)

	return &info, nil
}

// DeleteRouteTable deletes the route table with the given ID.
//
//cloudemu:operation arm
func (m *Mock) DeleteRouteTable(ctx context.Context, id string) error {
	if err := m.checkRouteTableUnused(ctx, id); err != nil {
		return err
	}

	return m.deleteRouteTable(ctx, id)
}

func (m *Mock) deleteRouteTable(ctx context.Context, id string) (err error) {
	defer m.Extensions().DeletedID(ctx, &err, m.routeTableID(ctx, id))

	if !m.routeTables.Delete(id) {
		return cerrors.Newf(cerrors.NotFound, "route table %q not found", id)
	}

	return nil
}

// DescribeRouteTables returns route tables matching the given IDs, or all if empty.
func (m *Mock) DescribeRouteTables(ctx context.Context, ids []string) ([]driver.RouteTable, error) {
	return describeScoped(ctx, m.routeTables, ids, func(v *routeTableData) string { return v.Subscription }, toRouteTableInfo), nil
}

// CreateRoute adds a route to the specified route table, copy-on-write: the
// route slice is rebuilt fresh onto a copy of the table under the store lock,
// so a reader holding the prior snapshot is unaffected.
func (m *Mock) CreateRoute(
	_ context.Context, routeTableID, destinationCIDR, targetID, targetType string,
) error {
	duplicate := false

	if !m.routeTables.Update(routeTableID, func(rt *routeTableData) *routeTableData {
		for i := range rt.Routes {
			if rt.Routes[i].DestinationCIDR == destinationCIDR {
				duplicate = true
				return rt
			}
		}

		cp := *rt
		cp.Routes = append(append([]driver.Route(nil), rt.Routes...), driver.Route{
			DestinationCIDR: destinationCIDR,
			TargetID:        targetID,
			TargetType:      targetType,
			State:           "active",
		})

		return &cp
	}) {
		return cerrors.Newf(cerrors.NotFound, "route table %q not found", routeTableID)
	}

	if duplicate {
		return cerrors.Newf(cerrors.AlreadyExists,
			"route for %q already exists in route table %q", destinationCIDR, routeTableID)
	}

	return nil
}

// DeleteRoute removes a route from the specified route table, copy-on-write.
func (m *Mock) DeleteRoute(_ context.Context, routeTableID, destinationCIDR string) error {
	removed := false

	if !m.routeTables.Update(routeTableID, func(rt *routeTableData) *routeTableData {
		idx := -1

		for i := range rt.Routes {
			if rt.Routes[i].DestinationCIDR == destinationCIDR {
				idx = i
				break
			}
		}

		if idx == -1 {
			return rt
		}

		removed = true
		next := make([]driver.Route, 0, len(rt.Routes)-1)
		next = append(next, rt.Routes[:idx]...)
		next = append(next, rt.Routes[idx+1:]...)

		cp := *rt
		cp.Routes = next

		return &cp
	}) {
		return cerrors.Newf(cerrors.NotFound, "route table %q not found", routeTableID)
	}

	if !removed {
		return cerrors.Newf(cerrors.NotFound, "route %q not found in route table %q",
			destinationCIDR, routeTableID)
	}

	return nil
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
