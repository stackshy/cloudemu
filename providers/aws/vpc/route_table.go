package vpc

import (
	"context"
	"slices"
	"sort"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// Route target type constants.
const (
	RouteTargetLocal   = "local"
	RouteTargetGateway = "gateway"
)

// Route-target not-found markers. A CreateRoute pointing at a gateway / NAT /
// peering that does not exist carries the matching marker so the wire layer can
// emit the resource-specific EC2 error code rather than a generic route-table
// not-found.
const (
	routeTargetIGWNotFound     = "InvalidInternetGatewayID.NotFound"
	routeTargetNATNotFound     = "InvalidNatGatewayID.NotFound"
	routeTargetPeeringNotFound = "InvalidVpcPeeringConnectionID.NotFound"
)

type routeTableData struct {
	ID     string
	VPCID  string
	Routes []driver.Route
	Tags   map[string]string
	// IsMain marks the route table EC2 creates alongside the VPC. It cannot be
	// deleted on its own and disappears with the VPC.
	IsMain bool
}

// CreateRouteTable creates a route table for the specified VPC.
func (m *Mock) CreateRouteTable(_ context.Context, cfg driver.RouteTableConfig) (*driver.RouteTable, error) {
	if cfg.VPCID == "" {
		return nil, errors.New(errors.InvalidArgument, "VPC ID is required")
	}

	v, ok := m.vpcs.Get(cfg.VPCID)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "vpc %q not found", cfg.VPCID)
	}

	id := idgen.GenerateID("rtb-")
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

	m.mu.RLock()
	info := toRouteTableInfo(rt)
	m.mu.RUnlock()

	return &info, nil
}

// DeleteRouteTable deletes the route table with the given ID.
//
// The VPC's main route table cannot be deleted on its own. Real EC2 refuses
// it, and a caller sweeping a VPC's route tables must skip it rather than
// treat the failure as a broken teardown.
func (m *Mock) DeleteRouteTable(_ context.Context, id string) error {
	rt, ok := m.routeTables.Get(id)
	if !ok {
		return errors.Newf(errors.NotFound, "route table %q not found", id)
	}

	if rt.IsMain {
		return errors.Newf(errors.FailedPrecondition,
			"cannot delete the main route table %q of vpc %q", id, rt.VPCID)
	}

	// Real EC2 refuses to delete a route table still associated with a subnet;
	// the caller must DisassociateRouteTable first.
	for _, a := range m.rtAssocs.All() {
		if a.RouteTableID == id && !a.Main {
			return errors.Newf(errors.FailedPrecondition,
				"route table %q has a subnet association %q and cannot be deleted", id, a.ID)
		}
	}

	m.mu.Lock()
	m.routeTables.Delete(id)
	// A Gateway endpoint that used the table loses it, the same as a
	// ModifyVpcEndpoint RemoveRouteTableId.
	m.dropRouteTableFromEndpoints(id)
	m.mu.Unlock()

	return nil
}

// DescribeRouteTables returns route tables matching the given IDs, or all if empty.
//
// Associations are joined in here rather than kept on the route table itself:
// they live in their own store (a subnet can be re-pointed at another table),
// and Describe is the only channel through which a caller can learn an
// association ID, which it must have before it can disassociate.
func (m *Mock) DescribeRouteTables(_ context.Context, ids []string) ([]driver.RouteTable, error) {
	m.mu.RLock()

	for _, id := range ids {
		if !m.routeTables.Has(id) {
			m.mu.RUnlock()

			return nil, errors.Newf(errors.NotFound, "route table %q not found", id)
		}
	}

	tables := describeResources(m.routeTables, ids, toRouteTableInfo)
	m.mu.RUnlock()

	byTable := make(map[string][]driver.RouteTableAssociation)

	for _, a := range m.rtAssocs.All() {
		byTable[a.RouteTableID] = append(byTable[a.RouteTableID], toRTAssocInfo(a))
	}

	for i := range tables {
		assocs := byTable[tables[i].ID]
		// Stable order: the backing store is a map, and a caller diffing
		// successive Describe calls should not see phantom churn.
		sort.Slice(assocs, func(x, y int) bool { return assocs[x].ID < assocs[y].ID })

		tables[i].Associations = assocs
	}

	return tables, nil
}

// CreateRoute adds a route to the specified route table.
func (m *Mock) CreateRoute(
	_ context.Context, routeTableID, destinationCIDR, targetID, targetType string,
) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	rt, ok := m.routeTables.Get(routeTableID)
	if !ok {
		return errors.Newf(errors.NotFound, "route table %q not found", routeTableID)
	}

	for _, r := range rt.Routes {
		if r.DestinationCIDR != "" && r.DestinationCIDR == destinationCIDR {
			return errors.Newf(errors.AlreadyExists,
				"route for %q already exists in route table %q", destinationCIDR, routeTableID)
		}
	}

	if err := m.validateRouteTarget(targetID); err != nil {
		return err
	}

	m.appendRoute(routeTableID, &driver.Route{
		DestinationCIDR: destinationCIDR,
		TargetID:        targetID,
		TargetType:      targetType,
		State:           "active",
	})

	return nil
}

// appendRoute adds r to the stored route table, if it exists.
func (m *Mock) appendRoute(routeTableID string, r *driver.Route) {
	_, _ = m.routeTables.Mutate(routeTableID, func(p **routeTableData) error {
		(*p).Routes = append((*p).Routes, *r)

		return nil
	})
}

// validateRouteTarget rejects a route pointing at a gateway / NAT / peering that
// does not exist, matching real EC2 (silently storing a dangling target is the
// bug this closes). Targets are keyed by id prefix so the rarer target types
// (virtual gateways, egress-only IGWs, transit gateways) pass through
// unvalidated rather than being wrongly rejected. The caller holds m.mu.
func (m *Mock) validateRouteTarget(targetID string) error {
	switch {
	case strings.HasPrefix(targetID, "igw-"):
		if !m.igws.Has(targetID) {
			return errors.Newf(errors.NotFound,
				"%s: internet gateway %q does not exist", routeTargetIGWNotFound, targetID)
		}
	case strings.HasPrefix(targetID, "nat-"):
		if !m.natGateways.Has(targetID) {
			return errors.Newf(errors.NotFound,
				"%s: NAT gateway %q does not exist", routeTargetNATNotFound, targetID)
		}
	case strings.HasPrefix(targetID, "pcx-"):
		if !m.peerings.Has(targetID) {
			return errors.Newf(errors.NotFound,
				"%s: peering connection %q does not exist", routeTargetPeeringNotFound, targetID)
		}
	}

	return nil
}

// DeleteRoute removes a route from the specified route table.
func (m *Mock) DeleteRoute(_ context.Context, routeTableID, destinationCIDR string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	found, err := m.routeTables.Mutate(routeTableID, func(p **routeTableData) error {
		rt := *p
		for i, r := range rt.Routes {
			// Prefix-list routes carry no CIDR, so an empty destination never
			// matches one of them.
			if r.DestinationCIDR != "" && r.DestinationCIDR == destinationCIDR {
				rt.Routes = append(rt.Routes[:i], rt.Routes[i+1:]...)
				return nil
			}
		}

		return errors.Newf(errors.NotFound, "route %q not found in route table %q",
			destinationCIDR, routeTableID)
	})
	if !found {
		return errors.Newf(errors.NotFound, "route table %q not found", routeTableID)
	}

	return err
}

// ReplaceRoute points the route for destinationCIDR at another target. It
// changes nothing when the table, the route or the target does not exist, which
// is also the order they are checked in.
func (m *Mock) ReplaceRoute(_ context.Context, routeTableID, destinationCIDR, targetID, targetType string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	found, err := m.routeTables.Mutate(routeTableID, func(p **routeTableData) error {
		rt := *p

		at := slices.IndexFunc(rt.Routes, func(r driver.Route) bool {
			return r.DestinationCIDR != "" && r.DestinationCIDR == destinationCIDR
		})
		if at < 0 {
			return errors.Newf(errors.NotFound, "route %q not found in route table %q", destinationCIDR, routeTableID)
		}

		if err := m.validateRouteTarget(targetID); err != nil {
			return err
		}

		rt.Routes = append(slices.Delete(rt.Routes, at, at+1), driver.Route{
			DestinationCIDR: destinationCIDR, TargetID: targetID, TargetType: targetType, State: routeStateActive,
		})

		return nil
	})
	if !found {
		return errors.NewReason(errors.NotFound, "InvalidRouteTableID.NotFound",
			"The route table ID '"+routeTableID+"' does not exist")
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
