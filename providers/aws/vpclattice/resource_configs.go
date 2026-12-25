package vpclattice

import (
	"context"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/vpclattice/driver"
)

const resourceStatusActive = "ACTIVE"

func resourceConfigNotFound(id string) error {
	return errors.Newf(errors.NotFound, "resource configuration %q not found", id)
}

func (m *Mock) cloneResourceConfig(c *driver.ResourceConfiguration) driver.ResourceConfiguration {
	out := *c.Clone()
	out.Status = m.observe(c.ID, c.Status)

	return out
}

func (m *Mock) CreateResourceConfiguration(
	_ context.Context, in *driver.CreateResourceConfigurationInput,
) (*driver.ResourceConfiguration, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	id, err := idgen.GenerateLongID("rc-")
	if err != nil {
		return nil, err
	}

	c := &driver.ResourceConfiguration{
		ID:                       id,
		ARN:                      m.arn("resourceconfiguration/" + id),
		Name:                     in.Name,
		Type:                     in.Type,
		Status:                   resourceStatusActive,
		Protocol:                 in.Protocol,
		CustomDomainName:         in.CustomDomainName,
		GroupDomain:              in.GroupDomain,
		PortRanges:               append([]string(nil), in.PortRanges...),
		Definition:               append([]byte(nil), in.Definition...),
		ResourceGatewayID:        idFromIdentifier(in.ResourceGatewayID),
		ResourceConfigGroupID:    idFromIdentifier(in.ResourceConfigGroupID),
		AllowAssociationToShared: in.AllowAssociationToShared,
		CreatedAt:                m.now(),
		LastUpdatedAt:            m.now(),
	}
	m.resourceConfigs.Set(id, c)
	m.writeTags(c.ARN, in.Tags)
	m.beginSettle(id)

	out := m.cloneResourceConfig(c)

	return &out, nil
}

func (m *Mock) GetResourceConfiguration(_ context.Context, identifier string) (*driver.ResourceConfiguration, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	id := idFromIdentifier(identifier)

	c, ok := m.resourceConfigs.Get(id)
	if !ok {
		return nil, resourceConfigNotFound(id)
	}

	out := m.cloneResourceConfig(c)

	return &out, nil
}

func (m *Mock) UpdateResourceConfiguration(
	_ context.Context, in *driver.UpdateResourceConfigurationInput,
) (*driver.ResourceConfiguration, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	id := idFromIdentifier(in.ID)

	var c *driver.ResourceConfiguration

	if found, _ := m.resourceConfigs.Mutate(id, func(p **driver.ResourceConfiguration) error {
		c = *p
		if in.PortRanges != nil {
			c.PortRanges = append([]string(nil), in.PortRanges...)
		}

		if len(in.Definition) > 0 {
			c.Definition = append([]byte(nil), in.Definition...)
		}

		if in.AllowAssociationToShared != nil {
			c.AllowAssociationToShared = *in.AllowAssociationToShared
		}

		c.LastUpdatedAt = m.now()

		return nil
	}); !found {
		return nil, resourceConfigNotFound(id)
	}

	out := m.cloneResourceConfig(c)

	return &out, nil
}

func (m *Mock) DeleteResourceConfiguration(_ context.Context, identifier string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	id := idFromIdentifier(identifier)

	if !m.resourceConfigs.Has(id) {
		return resourceConfigNotFound(id)
	}

	m.statusSettle.Clear(id)
	m.resourceConfigs.Delete(id)

	return nil
}

func (m *Mock) ListResourceConfigurations(_ context.Context) ([]driver.ResourceConfiguration, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return sortedValues(m.resourceConfigs.All(), m.cloneResourceConfig), nil
}
