package vpc

import (
	"context"
	"fmt"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// eipPublicIPBase is the first octet pair of the RFC 2544 benchmarking range
// (198.18.0.0/15) elastic IPs are allocated from. Real EIPs are publicly
// routable addresses; unlike mockPublicIP (used for NAT gateways' private-side
// address, which is deliberately RFC1918-looking), an Elastic IP must not look
// like a private address to a caller inspecting it. 198.18.0.0/15 is reserved
// by IANA for network-device benchmarking, so it is guaranteed non-RFC1918 and
// safely non-routable, while still spanning enough addresses (two full /16s) to
// keep the same two-octet spread mockPublicIP uses.
const eipPublicIPBase = 18

// mockElasticPublicIP deterministically derives a public-looking IPv4 address
// for an Elastic IP from its allocation id, the same character-sum scheme
// mockPublicIP uses for private-looking addresses.
func mockElasticPublicIP(id string) string {
	var sum int
	for _, c := range id {
		sum += int(c)
	}

	secondOctet := eipPublicIPBase + (sum/(maxOctetValue*maxOctetValue))%2
	octet3 := (sum / maxOctetValue) % maxOctetValue
	octet4 := sum % maxOctetValue

	return fmt.Sprintf("198.%d.%d.%d", secondOctet, octet3, octet4)
}

type eipData struct {
	AllocationID       string
	PublicIP           string
	AssociationID      string
	InstanceID         string
	NetworkInterfaceID string
	PrivateIP          string
	Tags               map[string]string
}

// AllocateAddress allocates a new elastic IP address.
//
//nolint:gocritic // hugeParam: cfg is passed by value to satisfy the Networking driver interface.
func (m *Mock) AllocateAddress(
	_ context.Context, cfg driver.ElasticIPConfig,
) (*driver.ElasticIP, error) {
	allocID := idgen.GenerateID("eipalloc-")

	eip := &eipData{
		AllocationID: allocID,
		PublicIP:     mockElasticPublicIP(allocID),
		Tags:         copyTags(cfg.Tags),
	}
	m.eips.Set(allocID, eip)

	info := toEIPInfo(eip)

	return &info, nil
}

// ReleaseAddress releases an elastic IP address.
func (m *Mock) ReleaseAddress(
	_ context.Context, allocationID string,
) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	eip, ok := m.eips.Get(allocationID)
	if !ok {
		return errors.Newf(
			errors.NotFound,
			"elastic IP %q not found", allocationID,
		)
	}

	if eip.AssociationID != "" {
		return errors.Newf(
			errors.FailedPrecondition,
			"elastic IP %q is still associated", allocationID,
		)
	}

	m.eips.Delete(allocationID)

	return nil
}

// DescribeAddresses returns elastic IPs matching the given
// allocation IDs, or all if ids is empty.
func (m *Mock) DescribeAddresses(
	_ context.Context, ids []string,
) ([]driver.ElasticIP, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return describeResources(m.eips, ids, toEIPInfo), nil
}

// AssociateAddress binds an elastic IP to an instance or, when
// in.NetworkInterfaceID is set, to a specific network interface (optionally at
// a secondary private address). Both ids given is refused first, then an
// instance the wired compute mock does not know (InvalidInstanceID.NotFound),
// then an unknown allocation or interface. Without SetInstanceResolver any
// instance id is taken.
func (m *Mock) AssociateAddress(
	ctx context.Context, allocationID string, in driver.AssociateAddressInput,
) (string, error) {
	if in.InstanceID != "" && in.NetworkInterfaceID != "" {
		return "", errors.NewReason(errors.InvalidArgument, "InvalidParameterCombination",
			"You may specify an instance ID or a network interface ID, but not both")
	}

	if in.InstanceID != "" && in.NetworkInterfaceID == "" {
		if err := m.checkInstanceExists(ctx, in.InstanceID); err != nil {
			return "", err
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	eip, ok := m.eips.Get(allocationID)
	if !ok {
		return "", errors.Newf(
			errors.NotFound,
			"elastic IP %q not found", allocationID,
		)
	}

	if in.NetworkInterfaceID != "" {
		if !m.enis.Has(in.NetworkInterfaceID) {
			return "", errors.Newf(errors.NotFound,
				"InvalidNetworkInterfaceID.NotFound: network interface %q not found", in.NetworkInterfaceID)
		}
	}

	// Real EC2 remaps automatically (reassociation is the default), so re-associating
	// an already-bound EIP replaces the target. An explicit AllowReassociation=false
	// makes the call fail when the EIP is already bound to a different target.
	if eip.AssociationID != "" && in.AllowReassociation != nil && !*in.AllowReassociation &&
		!sameEIPTarget(eip, in) {
		return "", errors.Newf(
			errors.AlreadyExists,
			"Resource.AlreadyAssociated: elastic IP %q is already associated", allocationID,
		)
	}

	// A fresh association id is returned each time.
	assocID := idgen.GenerateID("eipassoc-")

	_, _ = m.eips.Mutate(allocationID, func(p **eipData) error {
		e := *p
		e.AssociationID = assocID
		e.InstanceID = in.InstanceID
		e.NetworkInterfaceID = in.NetworkInterfaceID
		e.PrivateIP = in.PrivateIP

		return nil
	})

	return assocID, nil
}

// DisassociateAddress removes an elastic IP association.
func (m *Mock) DisassociateAddress(
	_ context.Context, associationID string,
) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for id, eip := range m.eips.All() {
		if eip.AssociationID != associationID {
			continue
		}

		m.clearEIPAssociation(id)

		return nil
	}

	return errors.Newf(
		errors.NotFound,
		"association %q not found", associationID,
	)
}

// DisassociateInstanceAddresses clears the association of every elastic IP bound
// to instanceID, leaving each EIP allocated but unassociated. Real EC2
// disassociates (does not release) an instance's EIPs on TerminateInstances, so
// the address survives the instance and can be reassociated. It is a no-op when
// the instance holds no EIP.
func (m *Mock) DisassociateInstanceAddresses(_ context.Context, instanceID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for id, eip := range m.eips.All() {
		if eip.InstanceID != instanceID {
			continue
		}

		m.clearEIPAssociation(id)
	}

	return nil
}

// clearEIPAssociation unbinds the Elastic IP stored at id from its target.
func (m *Mock) clearEIPAssociation(id string) {
	_, _ = m.eips.Mutate(id, func(p **eipData) error {
		e := *p
		e.AssociationID = ""
		e.InstanceID = ""
		e.NetworkInterfaceID = ""
		e.PrivateIP = ""

		return nil
	})
}

// sameEIPTarget reports whether the requested association points at the target
// the EIP already holds, in which case a strict re-associate is idempotent.
func sameEIPTarget(eip *eipData, in driver.AssociateAddressInput) bool {
	return eip.InstanceID == in.InstanceID && eip.NetworkInterfaceID == in.NetworkInterfaceID
}

func toEIPInfo(eip *eipData) driver.ElasticIP {
	return driver.ElasticIP{
		AllocationID:       eip.AllocationID,
		PublicIP:           eip.PublicIP,
		AssociationID:      eip.AssociationID,
		InstanceID:         eip.InstanceID,
		NetworkInterfaceID: eip.NetworkInterfaceID,
		PrivateIP:          eip.PrivateIP,
		Tags:               copyTags(eip.Tags),
	}
}
