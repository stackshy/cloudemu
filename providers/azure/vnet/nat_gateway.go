package vnet

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// NAT gateway state constants.
const (
	NATStateAvailable = "available"
)

type natGatewayData struct {
	ID        string
	SubnetID  string
	VPCID     string
	PublicIP  string
	State     string
	CreatedAt string
	Tags      map[string]string
	// AllocationID is the Elastic IP allocation bound to this NAT gateway, set
	// when the caller passes NATGatewayConfig.AllocationID. Unlike AWS, an
	// Azure NAT gateway is not bound to a subnet at creation time (subnets
	// attach to it afterwards via their own natGateway reference), so SubnetID
	// stays empty for the Azure wire handler's normal flow.
	AllocationID string
	// Location, SKU, IdleTimeoutMinutes and Zones are the Azure NAT gateway's
	// region, sku.name, idleTimeoutInMinutes and zones.
	Location           string
	SKU                string
	IdleTimeoutMinutes int
	Zones              []string

	// Subscription is the subscription of the resource group.
	Subscription string
}

// Azure NAT gateway defaults a real natGateways GET reports when the request
// omits them: the Standard SKU (the only one) and a 4-minute idle timeout.
const (
	defaultNATGatewaySKU     = "Standard"
	defaultNATGatewayIdleMin = 4
	defaultNATGatewayRegion  = "eastus"
)

// applyNATGatewayDefaults fills the Azure NAT gateway fields ARM defaults when
// the request omits them.
//
//nolint:gocritic // hugeParam: cfg mirrors CreateNATGateway's driver signature.
func applyNATGatewayDefaults(cfg driver.NATGatewayConfig) driver.NATGatewayConfig {
	if cfg.SKU == "" {
		cfg.SKU = defaultNATGatewaySKU
	}

	if cfg.IdleTimeoutMinutes == 0 {
		cfg.IdleTimeoutMinutes = defaultNATGatewayIdleMin
	}

	if cfg.Location == "" {
		cfg.Location = defaultNATGatewayRegion
	}

	return cfg
}

// CreateNATGateway creates a NAT gateway, optionally binding it to a subnet
// (AWS-style, if a caller passes one) and/or a public IP allocation (Azure's
// natGateways.properties.publicIpAddresses). Binding an already-associated
// allocation is rejected, matching a public IP that can only serve one
// resource at a time.
//
//cloudemu:operation arm
//nolint:gocritic // hugeParam: the driver interface passes cfg by value.
func (m *Mock) CreateNATGateway(ctx context.Context, cfg driver.NATGatewayConfig) (*driver.NATGateway, error) {
	var vpcID string

	if cfg.SubnetID != "" {
		subnet, ok := m.subnets.Get(cfg.SubnetID)
		if !ok {
			return nil, cerrors.Newf(cerrors.NotFound, "subnet %q not found", cfg.SubnetID)
		}

		vpcID = subnet.VPCID
	}

	id := idgen.GenerateID("natgw-")

	allocationID, err := m.natGatewayAllocation(ctx, id, &cfg)
	if err != nil {
		return nil, err
	}

	cfg = applyNATGatewayDefaults(cfg)

	nat := &natGatewayData{
		Subscription:       m.newSub(ctx),
		ID:                 id,
		SubnetID:           cfg.SubnetID,
		VPCID:              vpcID,
		State:              NATStateAvailable,
		CreatedAt:          m.opts.Clock.Now().Format(timeFormat),
		Tags:               copyTags(cfg.Tags),
		Location:           cfg.Location,
		SKU:                cfg.SKU,
		IdleTimeoutMinutes: cfg.IdleTimeoutMinutes,
		Zones:              append([]string(nil), cfg.Zones...),
	}

	if allocationID != "" {
		publicIP, err := m.bindNATGatewayAllocation(allocationID)
		if err != nil {
			return nil, err
		}

		nat.AllocationID = allocationID
		nat.PublicIP = publicIP
	}

	m.natGateways.Set(id, nat)

	info := toNATGatewayInfo(nat)

	return &info, nil
}

// natGatewayAllocation returns the allocation a NAT gateway binds: the first of
// the public IPs the caller names by ARM id, or the allocation it holds.
func (m *Mock) natGatewayAllocation(ctx context.Context, gatewayID string, cfg *driver.NATGatewayConfig) (string, error) {
	if len(cfg.PublicIPIDs) == 0 {
		return cfg.AllocationID, nil
	}

	id := cfg.PublicIPIDs[0]

	ref, ok := driver.ParseAzureResourceID(id)
	if !ok || ref.Type != typePublicIPs {
		return "", cerrors.Newf(cerrors.InvalidArgument, "malformed publicIpAddresses[0].id %q", id)
	}

	sub := m.newSub(ctx)
	if nat, held := m.natGateways.Get(gatewayID); held {
		sub = nat.Subscription
	}

	// A NAT gateway only takes public IPs of its own subscription.
	if !m.reaches(ref.Subscription, sub) {
		return "", cerrors.Newf(cerrors.InvalidArgument, "public IP %q is not in subscription %q of the NAT gateway", id, sub)
	}

	pip, err := m.FindAzurePublicIP(scope.WithSubscription(ctx, sub), ref.ResourceGroup, ref.Name)
	if err != nil {
		return "", err
	}

	if owner := m.publicIPOwner(id, pip.AllocationID, "", gatewayID); owner != "" {
		return "", cerrors.NewReasonf(cerrors.FailedPrecondition, driver.AzureCodePublicIPAddressInUse,
			"public IP %q is already associated with %s", id, owner)
	}

	return pip.AllocationID, nil
}

// bindNATGatewayAllocation atomically marks the given Elastic IP allocation as
// associated (rejecting one already in use) and returns its address, so the
// check-and-set can't race a concurrent AssociateAddress/CreateNATGateway call.
func (m *Mock) bindNATGatewayAllocation(allocationID string) (string, error) {
	var (
		conflict error
		address  string
	)

	found := m.eips.Update(allocationID, func(e *eipData) *eipData {
		if e.AssociationID != "" {
			conflict = cerrors.NewReasonf(cerrors.FailedPrecondition, driver.AzureCodePublicIPAddressInUse,
				"public IP %q is already associated", allocationID)

			return e
		}

		cp := *e
		cp.AssociationID = idgen.GenerateID("natgwassoc-")
		address = cp.PublicIP

		return &cp
	})

	if !found {
		return "", cerrors.Newf(cerrors.NotFound, "public IP %q not found", allocationID)
	}

	if conflict != nil {
		return "", conflict
	}

	return address, nil
}

// DeleteNATGateway deletes the NAT gateway with the given ID, freeing any
// bound Elastic IP allocation so it can be released or reused.
//
//cloudemu:operation arm
func (m *Mock) DeleteNATGateway(ctx context.Context, id string) error {
	if err := m.checkNATGatewayUnused(ctx, id); err != nil {
		return err
	}

	return m.deleteNATGateway(ctx, id)
}

func (m *Mock) deleteNATGateway(ctx context.Context, id string) (err error) {
	defer m.Extensions().DeletedID(ctx, &err, m.natGatewayID(ctx, id))

	var allocationID string

	// Read the bound allocation and delete the gateway in one locked span so the
	// two cannot be split by a concurrent update.
	found := m.natGateways.UpdateOrDelete(id, func(n *natGatewayData) (*natGatewayData, bool) {
		allocationID = n.AllocationID
		return nil, false // delete
	})
	if !found {
		return cerrors.Newf(cerrors.NotFound, "NAT gateway %q not found", id)
	}

	if allocationID != "" {
		m.eips.Update(allocationID, clearEIPAssociation)
	}

	return nil
}

// UpdateAzureNATGateway re-applies the mutable fields of an existing NAT gateway
// (its bound public-IP allocation, tags, sku, idle timeout and zones), so a repeat ARM CreateOrUpdate PUT
// re-associates the public IP and reflects tag changes rather than discarding
// them. When the requested allocation differs from the current one it binds the
// new public IP first (rejecting one already in use) and only then frees the
// previous binding, so a failed rebind leaves the gateway untouched. An empty
// allocationID detaches any bound public IP. The gateway change itself is
// applied copy-on-write via a single final Update.
//
// This spans two stores (natGateways for the gateway, eips for the binding),
// which no single memstore lock can cover, so the read-then-rebind-then-write is
// not one atomic span: two concurrent PUTs to the SAME gateway can lose an
// update. That is a same-resource TOCTOU, not a data race (every write is COW
// through a store lock), and real ARM serializes PUTs on one resource; folding
// it fully atomic would require nesting the eips store lock inside a
// natGateways Update callback, which the package deliberately avoids.
//
//cloudemu:operation arm
//nolint:gocritic // hugeParam: cfg mirrors CreateNATGateway's driver signature.
func (m *Mock) UpdateAzureNATGateway(ctx context.Context, id string, cfg driver.NATGatewayConfig) error {
	cfg = applyNATGatewayDefaults(cfg)

	nat, ok := m.natGateways.Get(id)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "NAT gateway %q not found", id)
	}

	allocationID, err := m.natGatewayAllocation(ctx, id, &cfg)
	if err != nil {
		return err
	}

	newPublicIP := nat.PublicIP

	if allocationID != nat.AllocationID {
		newPublicIP = ""

		if allocationID != "" {
			address, err := m.bindNATGatewayAllocation(allocationID)
			if err != nil {
				return err
			}

			newPublicIP = address
		}

		if nat.AllocationID != "" {
			m.eips.Update(nat.AllocationID, clearEIPAssociation)
		}
	}

	// Single copy-on-write swap applies the (possibly unchanged) allocation and
	// the new tags onto a fresh *natGatewayData, never mutating the shared one.
	m.natGateways.Update(id, func(n *natGatewayData) *natGatewayData {
		cp := *n
		cp.AllocationID = allocationID
		cp.PublicIP = newPublicIP
		cp.Tags = copyTags(cfg.Tags)
		cp.Location = cfg.Location
		cp.SKU = cfg.SKU
		cp.IdleTimeoutMinutes = cfg.IdleTimeoutMinutes
		cp.Zones = append([]string(nil), cfg.Zones...)

		return &cp
	})

	return nil
}

// DescribeNATGateways returns NAT gateways matching the given IDs, or all if empty.
func (m *Mock) DescribeNATGateways(ctx context.Context, ids []string) ([]driver.NATGateway, error) {
	return describeScoped(ctx, m.natGateways, ids, func(v *natGatewayData) string { return v.Subscription }, toNATGatewayInfo), nil
}

func toNATGatewayInfo(n *natGatewayData) driver.NATGateway {
	return driver.NATGateway{
		ID:                 n.ID,
		SubnetID:           n.SubnetID,
		VPCID:              n.VPCID,
		PublicIP:           n.PublicIP,
		State:              n.State,
		CreatedAt:          n.CreatedAt,
		Tags:               copyTags(n.Tags),
		AllocationID:       n.AllocationID,
		Location:           n.Location,
		SKU:                n.SKU,
		IdleTimeoutMinutes: n.IdleTimeoutMinutes,
		Zones:              append([]string(nil), n.Zones...),
	}
}
