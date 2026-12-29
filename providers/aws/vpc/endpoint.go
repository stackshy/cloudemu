package vpc

import (
	"context"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// vpcEndpointTypeInterface is the endpoint type that provisions a backing ENI in
// each specified subnet. Gateway-type endpoints hold no interfaces.
const vpcEndpointTypeInterface = "Interface"

// vpcEndpointTypeGateway is the endpoint type that routes to the service
// through a prefix-list route in each of its route tables.
const vpcEndpointTypeGateway = "Gateway"

// endpointENIDescription is the description stamped on the ENIs an Interface
// endpoint occupies, so DeleteVpcEndpoint can release exactly this endpoint's set.
func endpointENIDescription(endpointID string) string {
	return "VPC Endpoint Interface " + endpointID
}

// copyStringSlice creates a shallow copy of a string slice.
func copyStringSlice(src []string) []string {
	if src == nil {
		return nil
	}

	out := make([]string, len(src))
	copy(out, src)

	return out
}

// CreateVPCEndpoint creates a new VPC endpoint.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) CreateVPCEndpoint(
	_ context.Context, cfg driver.VPCEndpointConfig,
) (*driver.VPCEndpoint, error) {
	if cfg.VPCID == "" {
		return nil, errors.Newf(
			errors.InvalidArgument, "VPC ID is required",
		)
	}

	if cfg.ServiceName == "" {
		return nil, errors.Newf(
			errors.InvalidArgument, "service name is required",
		)
	}

	if !m.vpcs.Has(cfg.VPCID) {
		return nil, errors.Newf(
			errors.NotFound, "vpc %q not found", cfg.VPCID,
		)
	}

	id := idgen.GenerateID("vpce-")

	ep := &driver.VPCEndpoint{
		ID:               id,
		VPCID:            cfg.VPCID,
		ServiceName:      cfg.ServiceName,
		EndpointType:     orDefaultStr(cfg.EndpointType, vpcEndpointTypeGateway),
		State:            "available",
		SubnetIDs:        copyStringSlice(cfg.SubnetIDs),
		SecurityGroupIDs: copyStringSlice(cfg.SecurityGroupIDs),
		Tags:             copyTags(cfg.Tags),
		CreatedAt:        m.opts.Clock.Now().Format(timeFormat),
	}

	// The route-table check, the store write and the route sync run under one
	// lock hold, so a concurrent Delete or a second endpoint for the same
	// service cannot slip in between.
	m.mu.Lock()
	defer m.mu.Unlock()

	rts, err := m.endpointRouteTables(ep, cfg.RouteTableIDs)
	if err != nil {
		return nil, err
	}

	ep.RouteTableIDs = rts

	// An Interface endpoint provisions one requester-managed ENI per subnet, which
	// consumes a subnet IP and (like a NAT gateway's ENI) blocks a premature subnet
	// or VPC delete. Gateway endpoints hold none.
	if cfg.EndpointType == vpcEndpointTypeInterface {
		for _, subnetID := range ep.SubnetIDs {
			eni := m.attachManagedENI(cfg.VPCID, subnetID, endpointENIDescription(id))
			ep.NetworkInterfaceIDs = append(ep.NetworkInterfaceIDs, eni.ID)
		}
	}

	m.endpoints.Set(id, ep)
	m.syncEndpointRoutes(ep)

	return ep.Clone(), nil
}

// DeleteVPCEndpoint deletes the VPC endpoint with the given ID, releasing any
// backing ENIs an Interface endpoint provisioned and the prefix-list routes a
// Gateway endpoint added.
func (m *Mock) DeleteVPCEndpoint(
	_ context.Context, id string,
) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	ep, ok := m.endpoints.Get(id)
	if !ok {
		return errors.Newf(
			errors.NotFound,
			"vpc endpoint %q not found", id,
		)
	}

	m.endpoints.Delete(id)
	m.releaseManagedENIs(endpointENIDescription(id))

	gone := *ep
	gone.RouteTableIDs = nil
	m.syncEndpointRoutes(&gone)

	return nil
}

// DescribeVPCEndpoints returns VPC endpoints matching the
// given IDs, or all endpoints if ids is empty.
//
// An explicitly named vpce- ID that does not exist is NotFound rather than an
// empty list, matching real EC2 (InvalidVpcEndpointId.NotFound).
func (m *Mock) DescribeVPCEndpoints(
	_ context.Context, ids []string,
) ([]driver.VPCEndpoint, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	for _, id := range ids {
		if !m.endpoints.Has(id) {
			return nil, errors.Newf(
				errors.NotFound, "vpc endpoint %q not found", id,
			)
		}
	}

	return describeResources(
		m.endpoints, ids, toEndpointInfo,
	), nil
}

// ModifyVPCEndpoint replaces an endpoint's id sets and tags. A nil set leaves
// that set unchanged. The AWS wire layer uses ModifyVPCEndpointSets instead.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) ModifyVPCEndpoint(
	_ context.Context, id string, cfg driver.VPCEndpointConfig,
) (*driver.VPCEndpoint, error) {
	// The field writes below go through the stored pointer, so they need m.mu:
	// DescribeVPCEndpoints and the EC2 tag writer touch the same record under it.
	m.mu.Lock()
	defer m.mu.Unlock()

	ep, ok := m.endpoints.Get(id)
	if !ok {
		return nil, errors.Newf(
			errors.NotFound,
			"vpc endpoint %q not found", id,
		)
	}

	var rts []string

	if cfg.RouteTableIDs != nil {
		var err error
		if rts, err = m.endpointRouteTables(ep, cfg.RouteTableIDs); err != nil {
			return nil, err
		}
	}

	var updated *driver.VPCEndpoint

	_, _ = m.endpoints.Mutate(id, func(p **driver.VPCEndpoint) error {
		e := *p
		if cfg.RouteTableIDs != nil {
			e.RouteTableIDs = rts
		}

		if len(cfg.SubnetIDs) > 0 {
			e.SubnetIDs = copyStringSlice(cfg.SubnetIDs)
		}

		if len(cfg.SecurityGroupIDs) > 0 {
			e.SecurityGroupIDs = copyStringSlice(cfg.SecurityGroupIDs)
		}

		if len(cfg.Tags) > 0 {
			e.Tags = copyTags(cfg.Tags)
		}

		updated = e

		return nil
	})

	if cfg.RouteTableIDs != nil {
		m.syncEndpointRoutes(updated)
	}

	return updated.Clone(), nil
}

func toEndpointInfo(ep *driver.VPCEndpoint) driver.VPCEndpoint {
	info := *ep.Clone()
	info.EndpointType = orDefaultStr(info.EndpointType, vpcEndpointTypeGateway)

	return info
}
