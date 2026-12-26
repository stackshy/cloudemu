package vpc

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

type eipData struct {
	AllocationID  string
	PublicIP      string
	AssociationID string
	InstanceID    string
	Tags          map[string]string
}

// AllocateAddress reserves a new external IP address.
//
//nolint:gocritic // hugeParam: cfg is passed by value to satisfy the Networking driver interface.
func (m *Mock) AllocateAddress(
	_ context.Context, cfg driver.ElasticIPConfig,
) (*driver.ElasticIP, error) {
	allocID := idgen.GCPID(
		m.opts.ProjectID,
		"addresses",
		idgen.GenerateID("addr-"),
	)

	eip := &eipData{
		AllocationID: allocID,
		PublicIP:     mockPublicIP(allocID),
		Tags:         copyTags(cfg.Tags),
	}
	m.eips.Set(allocID, eip)

	info := toEIPInfo(eip)

	return &info, nil
}

// ReleaseAddress releases a reserved external IP address.
func (m *Mock) ReleaseAddress(
	_ context.Context, allocationID string,
) error {
	eip, ok := m.eips.Get(allocationID)
	if !ok {
		return cerrors.Newf(
			cerrors.NotFound,
			"address %q not found", allocationID,
		)
	}

	if eip.AssociationID != "" {
		return cerrors.Newf(
			cerrors.FailedPrecondition,
			"address %q is still associated", allocationID,
		)
	}

	m.eips.Delete(allocationID)

	return nil
}

// DescribeAddresses returns external IPs matching the given
// allocation IDs, or all if ids is empty.
func (m *Mock) DescribeAddresses(
	_ context.Context, ids []string,
) ([]driver.ElasticIP, error) {
	return describeResources(m.eips, ids, toEIPInfo), nil
}

// AssociateAddress associates an external IP with an instance.
func (m *Mock) AssociateAddress(
	_ context.Context, allocationID string, in driver.AssociateAddressInput,
) (string, error) {
	assocID := idgen.GCPID(
		m.opts.ProjectID,
		"addressAssociations",
		idgen.GenerateID("assoc-"),
	)

	found, err := m.eips.Mutate(allocationID, func(p **eipData) error {
		if (*p).AssociationID != "" {
			return cerrors.Newf(
				cerrors.FailedPrecondition,
				"address %q is already associated", allocationID,
			)
		}

		(*p).AssociationID = assocID
		(*p).InstanceID = in.InstanceID

		return nil
	})
	if !found {
		return "", cerrors.Newf(
			cerrors.NotFound,
			"address %q not found", allocationID,
		)
	}

	if err != nil {
		return "", err
	}

	return assocID, nil
}

// DisassociateAddress removes an external IP association.
func (m *Mock) DisassociateAddress(
	_ context.Context, associationID string,
) error {
	notFound := cerrors.Newf(
		cerrors.NotFound,
		"association %q not found", associationID,
	)

	for id, eip := range m.eips.All() {
		if eip.AssociationID != associationID {
			continue
		}

		// Checked again under the store lock: another call may have ended the
		// association meanwhile.
		found, err := m.eips.Mutate(id, func(p **eipData) error {
			if (*p).AssociationID != associationID {
				return notFound
			}

			(*p).AssociationID = ""
			(*p).InstanceID = ""

			return nil
		})
		if !found {
			return notFound
		}

		return err
	}

	return notFound
}

func toEIPInfo(eip *eipData) driver.ElasticIP {
	return driver.ElasticIP{
		AllocationID:  eip.AllocationID,
		PublicIP:      eip.PublicIP,
		AssociationID: eip.AssociationID,
		InstanceID:    eip.InstanceID,
		Tags:          copyTags(eip.Tags),
	}
}
