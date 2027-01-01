package appflow

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/appflow/driver"
)

// CreateConnectorProfile provisions a new connector profile with a stable
// connectorProfileArn, a derived credentialsArn, and create/update timestamps.
// A profile name already in use yields a ConflictException. A CustomConnector
// profile must name a registered connector or one AWS provides under
// that type: a missing label is a ValidationException, and AWS answers an
// unknown label with a 404 saying the connector is not registered.
func (m *Mock) CreateConnectorProfile(_ context.Context,
	in *driver.CreateConnectorProfileInput) (*driver.ConnectorProfile, error) {
	if in.ConnectorProfileName == "" {
		return nil, validation("connectorProfileName is required")
	}

	if in.ConnectorType == "" {
		return nil, validation("connectorType is required")
	}

	if in.ConnectorType == driver.ConnectorTypeCustom {
		if in.ConnectorLabel == "" {
			return nil, validation("connectorLabel is required for connectorType %s", driver.ConnectorTypeCustom)
		}

		if !isAWSCustomConnector(in.ConnectorLabel) && !m.connectors.Has(in.ConnectorLabel) {
			return nil, notFound("Connector:%s is not registered. "+
				"Please register it first before creating ConnectorProfile.", in.ConnectorLabel)
		}
	}

	now := m.now()

	profile := driver.ConnectorProfile{
		ConnectorProfileName: in.ConnectorProfileName,
		ConnectorProfileArn:  m.connectorProfileARN(in.ConnectorProfileName),
		ConnectorType:        in.ConnectorType,
		ConnectorLabel:       in.ConnectorLabel,
		ConnectionMode:       in.ConnectionMode,
		CredentialsArn:       m.credentialsARN(in.ConnectorProfileName),
		CreatedAt:            now,
		LastUpdatedAt:        now,
		Extra:                copyExtra(in.Extra),
	}

	if !m.profiles.SetIfAbsent(in.ConnectorProfileName, profile) {
		return nil, conflict("connector profile %s already exists", in.ConnectorProfileName)
	}

	out := copyProfile(&profile)

	return &out, nil
}

// UpdateConnectorProfile replaces the mutable configuration of a connector
// profile while preserving its computed arn, credentialsArn, connectorType, and
// createdAt. It bumps lastUpdatedAt.
func (m *Mock) UpdateConnectorProfile(_ context.Context,
	in *driver.UpdateConnectorProfileInput) (*driver.ConnectorProfile, error) {
	var updated driver.ConnectorProfile

	ok := m.profiles.Update(in.ConnectorProfileName, func(p driver.ConnectorProfile) driver.ConnectorProfile {
		p.Extra = copyExtra(in.Extra)
		p.LastUpdatedAt = m.now()
		updated = p

		return p
	})
	if !ok {
		return nil, notFound("connector profile %s not found", in.ConnectorProfileName)
	}

	out := copyProfile(&updated)

	return &out, nil
}

// DeleteConnectorProfile removes a connector profile. A profile referenced by a
// flow yields a ConflictException unless forceDelete is set.
func (m *Mock) DeleteConnectorProfile(_ context.Context, name string, forceDelete bool) error {
	if !m.profiles.Has(name) {
		return notFound("connector profile %s not found", name)
	}

	if !forceDelete {
		flows := m.flows.SortedValues()
		for i := range flows {
			for _, ref := range connectorProfileNames(flows[i].Extra) {
				if ref == name {
					return conflict("connector profile %s is in use by flow %s", name, flows[i].FlowName)
				}
			}
		}
	}

	m.profiles.Delete(name)

	return nil
}

// DescribeConnectorProfiles returns a deterministic, deep-copied page of the
// connector profiles, optionally filtered by name and/or connector type.
func (m *Mock) DescribeConnectorProfiles(_ context.Context, names []string, connectorType string,
	page driver.Page) ([]driver.ConnectorProfile, string, error) {
	wanted := make(map[string]bool, len(names))
	for _, n := range names {
		wanted[n] = true
	}

	stored := m.profiles.SortedValues()

	all := make([]driver.ConnectorProfile, 0, len(stored))

	for i := range stored {
		p := &stored[i]
		if len(wanted) > 0 && !wanted[p.ConnectorProfileName] {
			continue
		}

		if connectorType != "" && p.ConnectorType != connectorType {
			continue
		}

		all = append(all, copyProfile(p))
	}

	start, end, next := paginate(len(all), page)

	return all[start:end], next, nil
}
