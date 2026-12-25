package vpc

import (
	"context"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

func orDefaultStr(v, def string) string {
	if v == "" {
		return def
	}

	return v
}

// CreateCustomerGateway creates a customer gateway (the on-prem VPN endpoint).
func (m *Mock) CreateCustomerGateway(_ context.Context, cfg driver.CustomerGatewayConfig) (*driver.CustomerGateway, error) {
	if cfg.IPAddress == "" {
		return nil, errors.New(errors.InvalidArgument, "customer gateway IP address is required")
	}

	cgw := &driver.CustomerGateway{
		ID:        idgen.GenerateID("cgw-"),
		IPAddress: cfg.IPAddress,
		BGPASN:    cfg.BGPASN,
		Type:      orDefaultStr(cfg.Type, "ipsec.1"),
		State:     "available",
		Tags:      copyTags(cfg.Tags),
	}
	m.customerGateways.Set(cgw.ID, cgw)

	out := *cgw.Clone()

	return &out, nil
}

// DeleteCustomerGateway deletes a customer gateway.
func (m *Mock) DeleteCustomerGateway(_ context.Context, id string) error {
	if !m.customerGateways.Delete(id) {
		return errors.Newf(errors.NotFound, "customer gateway %q not found", id)
	}

	return nil
}

// DescribeCustomerGateways returns customer gateways matching ids.
func (m *Mock) DescribeCustomerGateways(_ context.Context, ids []string) ([]driver.CustomerGateway, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return describeResources(m.customerGateways, ids, cloneCustomerGateway), nil
}

// CreateVPNGateway creates a virtual private gateway.
func (m *Mock) CreateVPNGateway(_ context.Context, cfg driver.VPNGatewayConfig) (*driver.VPNGateway, error) {
	asn := cfg.AmazonSideASN
	if asn == 0 {
		asn = defaultAmazonSideASN
	}

	vgw := &driver.VPNGateway{
		ID:            idgen.GenerateID("vgw-"),
		Type:          orDefaultStr(cfg.Type, "ipsec.1"),
		State:         "available",
		AmazonSideASN: asn,
		Tags:          copyTags(cfg.Tags),
	}
	m.vpnGateways.Set(vgw.ID, vgw)

	out := *vgw.Clone()

	return &out, nil
}

// DeleteVPNGateway deletes a virtual private gateway.
func (m *Mock) DeleteVPNGateway(_ context.Context, id string) error {
	if !m.vpnGateways.Delete(id) {
		return errors.Newf(errors.NotFound, "vpn gateway %q not found", id)
	}

	return nil
}

// DescribeVPNGateways returns VPN gateways matching ids.
func (m *Mock) DescribeVPNGateways(_ context.Context, ids []string) ([]driver.VPNGateway, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return describeResources(m.vpnGateways, ids, cloneVPNGateway), nil
}

// AttachVPNGateway attaches a VPN gateway to a VPC.
func (m *Mock) AttachVPNGateway(_ context.Context, vpnGatewayID, vpcID string) (*driver.VPNGateway, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.vpnGateways.Has(vpnGatewayID) {
		return nil, errors.Newf(errors.NotFound, "vpn gateway %q not found", vpnGatewayID)
	}

	if !m.vpcs.Has(vpcID) {
		return nil, errors.Newf(errors.InvalidArgument, "vpc %q not found", vpcID)
	}

	var out driver.VPNGateway

	_, _ = m.vpnGateways.Mutate(vpnGatewayID, func(p **driver.VPNGateway) error {
		(*p).AttachedVPCID = vpcID
		(*p).AttachmentState = stateAttached
		out = *(*p).Clone()

		return nil
	})

	return &out, nil
}

// DetachVPNGateway detaches a VPN gateway from a VPC.
func (m *Mock) DetachVPNGateway(_ context.Context, vpnGatewayID, vpcID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	found, err := m.vpnGateways.Mutate(vpnGatewayID, func(p **driver.VPNGateway) error {
		vgw := *p
		if vgw.AttachedVPCID != vpcID {
			return errors.Newf(errors.InvalidArgument, "vpn gateway %q is not attached to vpc %q", vpnGatewayID, vpcID)
		}

		vgw.AttachedVPCID = ""
		vgw.AttachmentState = "detached"

		return nil
	})
	if !found {
		return errors.Newf(errors.NotFound, "vpn gateway %q not found", vpnGatewayID)
	}

	return err
}

// CreateVPNConnection creates a site-to-site VPN connection.
//
//nolint:gocritic // cfg matches the driver signature.
func (m *Mock) CreateVPNConnection(_ context.Context, cfg driver.VPNConnectionConfig) (*driver.VPNConnection, error) {
	if !m.customerGateways.Has(cfg.CustomerGatewayID) {
		return nil, errors.Newf(errors.InvalidArgument, "customer gateway %q not found", cfg.CustomerGatewayID)
	}

	if cfg.VPNGatewayID == "" && cfg.TransitGatewayID == "" {
		return nil, errors.New(errors.InvalidArgument, "a vpn gateway or transit gateway is required")
	}

	if cfg.VPNGatewayID != "" && !m.vpnGateways.Has(cfg.VPNGatewayID) {
		return nil, errors.Newf(errors.InvalidArgument, "vpn gateway %q not found", cfg.VPNGatewayID)
	}

	if cfg.TransitGatewayID != "" && !m.transitGateways.Has(cfg.TransitGatewayID) {
		return nil, errors.Newf(errors.InvalidArgument, "transit gateway %q not found", cfg.TransitGatewayID)
	}

	vpn := &driver.VPNConnection{
		ID:                idgen.GenerateID("vpn-"),
		CustomerGatewayID: cfg.CustomerGatewayID,
		VPNGatewayID:      cfg.VPNGatewayID,
		TransitGatewayID:  cfg.TransitGatewayID,
		Type:              orDefaultStr(cfg.Type, "ipsec.1"),
		State:             "available",
		StaticRoutesOnly:  cfg.StaticRoutesOnly,
		Tags:              copyTags(cfg.Tags),
	}
	m.vpnConnections.Set(vpn.ID, vpn)

	out := *vpn.Clone()

	return &out, nil
}

// DeleteVPNConnection deletes a VPN connection.
func (m *Mock) DeleteVPNConnection(_ context.Context, id string) error {
	if !m.vpnConnections.Delete(id) {
		return errors.Newf(errors.NotFound, "vpn connection %q not found", id)
	}

	return nil
}

// DescribeVPNConnections returns VPN connections matching ids.
func (m *Mock) DescribeVPNConnections(_ context.Context, ids []string) ([]driver.VPNConnection, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return describeResources(m.vpnConnections, ids, cloneVPNConnection), nil
}

// CreateVPNConnectionRoute adds a static route to a VPN connection.
func (m *Mock) CreateVPNConnectionRoute(_ context.Context, vpnConnectionID, destinationCIDR string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	found, _ := m.vpnConnections.Mutate(vpnConnectionID, func(p **driver.VPNConnection) error {
		vpn := *p
		for _, rt := range vpn.Routes {
			if rt.DestinationCIDR == destinationCIDR {
				return nil
			}
		}

		vpn.Routes = append(vpn.Routes, driver.VPNConnectionRoute{DestinationCIDR: destinationCIDR, State: "available"})

		return nil
	})
	if !found {
		return errors.Newf(errors.NotFound, "vpn connection %q not found", vpnConnectionID)
	}

	return nil
}

// DeleteVPNConnectionRoute removes a static route from a VPN connection.
func (m *Mock) DeleteVPNConnectionRoute(_ context.Context, vpnConnectionID, destinationCIDR string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	found, _ := m.vpnConnections.Mutate(vpnConnectionID, func(p **driver.VPNConnection) error {
		vpn := *p
		kept := vpn.Routes[:0:0]

		for _, rt := range vpn.Routes {
			if rt.DestinationCIDR != destinationCIDR {
				kept = append(kept, rt)
			}
		}

		vpn.Routes = kept

		return nil
	})
	if !found {
		return errors.Newf(errors.NotFound, "vpn connection %q not found", vpnConnectionID)
	}

	return nil
}

// ModifyVPNConnection re-targets a VPN connection to a different gateway.
func (m *Mock) ModifyVPNConnection(_ context.Context, id, transitGatewayID, vpnGatewayID string) (*driver.VPNConnection, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.vpnConnections.Has(id) {
		return nil, errors.Newf(errors.NotFound, "vpn connection %q not found", id)
	}

	if transitGatewayID != "" && !m.transitGateways.Has(transitGatewayID) {
		return nil, errors.Newf(errors.InvalidArgument, "transit gateway %q not found", transitGatewayID)
	}

	if vpnGatewayID != "" && !m.vpnGateways.Has(vpnGatewayID) {
		return nil, errors.Newf(errors.InvalidArgument, "vpn gateway %q not found", vpnGatewayID)
	}

	var out driver.VPNConnection

	_, _ = m.vpnConnections.Mutate(id, func(p **driver.VPNConnection) error {
		vpn := *p
		if transitGatewayID != "" {
			vpn.TransitGatewayID = transitGatewayID
			vpn.VPNGatewayID = ""
		}

		if vpnGatewayID != "" {
			vpn.VPNGatewayID = vpnGatewayID
			vpn.TransitGatewayID = ""
		}

		out = *vpn.Clone()

		return nil
	})

	return &out, nil
}

func cloneCustomerGateway(x *driver.CustomerGateway) driver.CustomerGateway { return *x.Clone() }

func cloneVPNConnection(x *driver.VPNConnection) driver.VPNConnection { return *x.Clone() }

func cloneVPNGateway(x *driver.VPNGateway) driver.VPNGateway { return *x.Clone() }
