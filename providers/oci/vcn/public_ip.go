package vcn

import (
	"context"
	"crypto/sha256"
	"fmt"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/ocierr"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

type publicIPData struct {
	AllocationID string
	Address      string
	// AssignedTo is the private IP OCID the address is assigned to. OCI
	// assigns a public IP to a private IP, not to an instance.
	AssignedTo string
	Lifetime   string
	Tags       map[string]string
}

// AllocateAddress reserves a public IP. cfg.AllocationMethod carries OCI's
// lifetime, defaulting to RESERVED.
//
//nolint:gocritic // hugeParam: cfg is passed by value to satisfy the Networking driver interface.
func (m *Mock) AllocateAddress(ctx context.Context, cfg driver.ElasticIPConfig) (*driver.ElasticIP, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	lifetime := cfg.AllocationMethod
	if lifetime == "" {
		lifetime = driver.OCILifetimeReserved
	}

	id := m.newOCID(typePublicIP)
	ip := &publicIPData{
		AllocationID: id,
		Address:      mockPublicIP(id),
		Lifetime:     lifetime,
		Tags:         copyTags(cfg.Tags),
	}

	m.publicIPs.Set(id, ip)
	m.record(ctx, id)

	info := toPublicIPInfo(ip)

	return &info, nil
}

// ReleaseAddress releases a public IP that is not assigned to anything.
func (m *Mock) ReleaseAddress(_ context.Context, allocationID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	ip, ok := m.publicIPs.Get(allocationID)
	if !ok {
		return publicIPNotFound(allocationID)
	}

	if ip.AssignedTo != "" {
		return cerrors.Newf(cerrors.FailedPrecondition, "public IP %q is still assigned", allocationID)
	}

	m.publicIPs.Delete(allocationID)
	m.forget(allocationID)

	return nil
}

// DescribeAddresses returns public IPs matching the given OCIDs, or all if empty.
func (m *Mock) DescribeAddresses(_ context.Context, ids []string) ([]driver.ElasticIP, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return describeResources(m.publicIPs, ids, toPublicIPInfo), nil
}

// AssociateAddress assigns a public IP to a private IP. The returned handle is
// the private IP's OCID, which is what OCI clears the assignment by. A private
// IP holds at most one public IP, and DisassociateAddress takes that handle,
// so a second address on the same private IP would be unaddressable.
func (m *Mock) AssociateAddress(_ context.Context, allocationID string, in driver.AssociateAddressInput) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	instanceID := in.InstanceID
	if instanceID == "" {
		return "", cerrors.New(cerrors.InvalidArgument, "private IP OCID is required")
	}

	if !m.privateIPs.Has(instanceID) {
		return "", privateIPNotFound(instanceID)
	}

	// publicIPFor scans the store the write below mutates, so it has to run
	// before it rather than inside its Update. m.mu is what makes the pair
	// atomic: without it two associates onto the same private IP both clear
	// this guard and each write a different record.
	if held := m.publicIPFor(instanceID); held != "" {
		return "", cerrors.Newf(cerrors.FailedPrecondition,
			"private IP %q already has public IP %s", instanceID, held)
	}

	err := mutate(m.publicIPs, allocationID, publicIPNotFound(allocationID), func(ip *publicIPData) error {
		if ip.AssignedTo != "" {
			return cerrors.Newf(cerrors.FailedPrecondition, "public IP %q is already assigned", allocationID)
		}

		ip.AssignedTo = instanceID

		return nil
	})
	if err != nil {
		return "", err
	}

	return instanceID, nil
}

// DisassociateAddress clears the assignment of the public IP pointing at the
// given private IP.
func (m *Mock) DisassociateAddress(_ context.Context, associationID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for _, held := range m.publicIPs.All() {
		if held.AssignedTo != associationID {
			continue
		}

		return mutate(m.publicIPs, held.AllocationID, publicIPNotFound(held.AllocationID),
			func(ip *publicIPData) error {
				ip.AssignedTo = ""

				return nil
			})
	}

	return cerrors.Newf(cerrors.NotFound, "no public IP assigned to %q", associationID)
}

// CreatePublicIP creates a public IP and assigns it when the spec names a
// private IP. A refused assignment leaves no public IP behind.
func (m *Mock) CreatePublicIP(ctx context.Context, spec driver.OCIPublicIPSpec) (*driver.ElasticIP, error) {
	if err := ocierr.RequireCompartment(spec.CompartmentID); err != nil {
		return nil, err
	}

	// An ephemeral address exists only on a private IP.
	if spec.Lifetime == driver.OCILifetimeEphemeral && spec.PrivateIPID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "privateIpId is required for an ephemeral public IP")
	}

	info, err := m.AllocateAddress(scope.WithCompartment(ctx, spec.CompartmentID),
		driver.ElasticIPConfig{AllocationMethod: spec.Lifetime, Tags: spec.Tags})
	if err != nil || spec.PrivateIPID == "" {
		return info, err
	}

	if err := m.assign(ctx, info.AllocationID, spec.PrivateIPID); err != nil {
		_ = m.ReleaseAddress(ctx, info.AllocationID)

		return nil, err
	}

	return m.GetPublicIP(ctx, info.AllocationID)
}

// AssignPublicIP implements driver.OCINetwork. An ephemeral address stays on
// the private IP it was created on; deleting it is the only way to let go.
func (m *Mock) AssignPublicIP(ctx context.Context, id, privateIPID string) error {
	info, err := m.GetPublicIP(ctx, id)
	if err != nil {
		return err
	}

	previous := info.AssociationID
	if privateIPID == previous {
		return nil
	}

	if info.AllocationMethod == driver.OCILifetimeEphemeral {
		return cerrors.Newf(cerrors.InvalidArgument,
			"ephemeral public IP %s cannot be reassigned or unassigned; delete it instead", id)
	}

	if previous != "" {
		if err := m.DisassociateAddress(ctx, previous); err != nil {
			return err
		}
	}

	if privateIPID == "" {
		return nil
	}

	if err := m.assign(ctx, id, privateIPID); err != nil {
		m.reassign(ctx, id, previous)

		return err
	}

	return nil
}

// DeletePublicIP implements driver.OCINetwork.
func (m *Mock) DeletePublicIP(ctx context.Context, id string) error {
	info, err := m.GetPublicIP(ctx, id)
	if err != nil {
		return err
	}

	if info.AssociationID != "" {
		if err := m.DisassociateAddress(ctx, info.AssociationID); err != nil {
			return err
		}
	}

	if err := m.ReleaseAddress(ctx, id); err != nil {
		m.reassign(ctx, id, info.AssociationID)

		return err
	}

	return nil
}

// reassign puts an address back on the private IP it was taken from. That one
// was free a moment ago; nothing better is left when it is not any more.
func (m *Mock) reassign(ctx context.Context, id, privateIPID string) {
	if privateIPID != "" {
		_, _ = m.AssociateAddress(ctx, id, driver.AssociateAddressInput{InstanceID: privateIPID})
	}
}

// assign binds a public IP to a private IP.
func (m *Mock) assign(ctx context.Context, id, privateIPID string) error {
	if err := m.publicIPAllowed(privateIPID); err != nil {
		return err
	}

	_, err := m.AssociateAddress(ctx, id, driver.AssociateAddressInput{InstanceID: privateIPID})

	return err
}

// publicIPAllowed refuses a private IP in a subnet that prohibits public ones.
// An unknown private IP passes: AssociateAddress reports it.
func (m *Mock) publicIPAllowed(privateIPID string) error {
	m.mu.RLock()
	defer m.mu.RUnlock()

	ip, ok := m.privateIPs.Get(privateIPID)
	if !ok {
		return nil
	}

	s, ok := m.subnets.Get(ip.SubnetID)
	if ok && s.Tags[driver.OCITagProhibitPublicIP] == "true" {
		return cerrors.Newf(cerrors.InvalidArgument, "subnet %s prohibits public IPs on its VNICs", s.ID)
	}

	return nil
}

func publicIPNotFound(id string) error {
	return cerrors.Newf(cerrors.NotFound, "public IP %q not found", id)
}

func toPublicIPInfo(ip *publicIPData) driver.ElasticIP {
	return driver.ElasticIP{
		AllocationID:     ip.AllocationID,
		PublicIP:         ip.Address,
		AssociationID:    ip.AssignedTo,
		InstanceID:       ip.AssignedTo,
		Tags:             copyTags(ip.Tags),
		AllocationMethod: ip.Lifetime,
	}
}

// mockPublicIP derives a stable address in OCI's public range from an OCID.
func mockPublicIP(id string) string {
	sum := sha256.Sum256([]byte(id))

	return fmt.Sprintf("129.146.%d.%d", sum[0], sum[1])
}
