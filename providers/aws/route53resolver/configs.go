package route53resolver

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/route53resolver/driver"
)

const (
	autodefinedReverseEnabled  = "ENABLED"
	autodefinedReverseDisabled = "DISABLED"
	autodefinedReverseLocal    = "USE_LOCAL_RESOURCE_SETTING"

	dnssecStatusEnabled  = "ENABLED"
	dnssecStatusDisabled = "DISABLED"
	dnssecStatusLocal    = "USE_LOCAL_RESOURCE_SETTING"

	flagEnable = "ENABLE"
	flagLocal  = "USE_LOCAL_RESOURCE_SETTING"
)

// autodefinedReverseFor maps a request flag to a stored autodefined-reverse
// status. Autodefined reverse-DNS rules are enabled by default in AWS.
func autodefinedReverseFor(flag string) string {
	switch flag {
	case flagEnable:
		return autodefinedReverseEnabled
	case flagLocal:
		return autodefinedReverseLocal
	default:
		return autodefinedReverseDisabled
	}
}

// dnssecStatusFor maps a request validation value to a stored DNSSEC status.
// DNSSEC validation is disabled by default in AWS.
func dnssecStatusFor(validation string) string {
	switch validation {
	case flagEnable:
		return dnssecStatusEnabled
	case flagLocal:
		return dnssecStatusLocal
	default:
		return dnssecStatusDisabled
	}
}

// resolverConfigFor returns the stored config for a VPC, materializing a
// default (autodefined reverse enabled) one on first access. Caller holds m.mu.
func (m *Mock) resolverConfigFor(resourceID string) *driver.ResolverConfig {
	if c, ok := m.rslvrConfigs.Get(resourceID); ok {
		return c
	}

	c := &driver.ResolverConfig{
		ID:                 idgen.GenerateID("rslvr-rc-"),
		OwnerID:            m.opts.AccountID,
		ResourceID:         resourceID,
		AutodefinedReverse: autodefinedReverseEnabled,
	}
	m.rslvrConfigs.Set(resourceID, c)

	return c
}

// dnssecConfigFor returns the stored DNSSEC config for a VPC, materializing a
// default (validation disabled) one on first access. Caller holds m.mu.
func (m *Mock) dnssecConfigFor(resourceID string) *driver.ResolverDnssecConfig {
	if c, ok := m.dnssecCfgs.Get(resourceID); ok {
		return c
	}

	c := &driver.ResolverDnssecConfig{
		ID:               idgen.GenerateID("rslvr-ds-"),
		OwnerID:          m.opts.AccountID,
		ResourceID:       resourceID,
		ValidationStatus: dnssecStatusDisabled,
	}
	m.dnssecCfgs.Set(resourceID, c)

	return c
}

func (m *Mock) GetResolverConfig(_ context.Context, resourceID string) (*driver.ResolverConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if c, ok := m.rslvrConfigs.Get(resourceID); ok {
		out := *c.Clone()

		return &out, nil
	}

	// A pure read never persists: return the AWS default (autodefined reverse
	// enabled) without materializing a record that would then pollute the List.
	return &driver.ResolverConfig{
		OwnerID:            m.opts.AccountID,
		ResourceID:         resourceID,
		AutodefinedReverse: autodefinedReverseEnabled,
	}, nil
}

func (m *Mock) UpdateResolverConfig(
	_ context.Context, resourceID, autodefinedReverseFlag string,
) (*driver.ResolverConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.resolverConfigFor(resourceID)

	var out driver.ResolverConfig

	_, _ = m.rslvrConfigs.Mutate(resourceID, func(p **driver.ResolverConfig) error {
		(*p).AutodefinedReverse = autodefinedReverseFor(autodefinedReverseFlag)
		out = *(*p).Clone()

		return nil
	})

	return &out, nil
}

func (m *Mock) ListResolverConfigs(_ context.Context, o driver.ListOptions) ([]driver.ResolverConfig, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return paginate(sortedValues(m.rslvrConfigs.All(), cloneResolverConfig), o, boundsResolverConfig)
}

func (m *Mock) GetResolverDnssecConfig(
	_ context.Context, resourceID string,
) (*driver.ResolverDnssecConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if c, ok := m.dnssecCfgs.Get(resourceID); ok {
		out := *c.Clone()

		return &out, nil
	}

	// A pure read never persists: return the AWS default (validation disabled).
	return &driver.ResolverDnssecConfig{
		OwnerID:          m.opts.AccountID,
		ResourceID:       resourceID,
		ValidationStatus: dnssecStatusDisabled,
	}, nil
}

func (m *Mock) UpdateResolverDnssecConfig(
	_ context.Context, resourceID, validation string,
) (*driver.ResolverDnssecConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.dnssecConfigFor(resourceID)

	var out driver.ResolverDnssecConfig

	_, _ = m.dnssecCfgs.Mutate(resourceID, func(p **driver.ResolverDnssecConfig) error {
		(*p).ValidationStatus = dnssecStatusFor(validation)
		out = *(*p).Clone()

		return nil
	})

	return &out, nil
}

func (m *Mock) ListResolverDnssecConfigs(
	_ context.Context, o driver.ListOptions,
) ([]driver.ResolverDnssecConfig, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return paginate(sortedValues(m.dnssecCfgs.All(), cloneDnssecConfig), o, boundsDefault)
}

func cloneDnssecConfig(x *driver.ResolverDnssecConfig) driver.ResolverDnssecConfig { return *x.Clone() }

func cloneResolverConfig(x *driver.ResolverConfig) driver.ResolverConfig { return *x.Clone() }
