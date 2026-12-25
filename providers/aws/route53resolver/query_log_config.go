package route53resolver

import (
	"context"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/route53resolver/driver"
)

const (
	qlcStatusCreated       = "CREATED"
	qlcStatusDeleting      = "DELETING"
	qlcAssocStatusActive   = "ACTIVE"
	qlcAssocStatusDeleting = "DELETING"
)

func qlcNotFound(id string) error {
	return errors.Newf(errors.NotFound, "resolver query log config %q not found", id)
}

// countQLCAssocs counts associations for a config. Caller holds m.mu.
func (m *Mock) countQLCAssocs(configID string) int32 {
	var n int

	for _, a := range m.qlcAssocs.All() {
		if a.ResolverQueryLogConfigID == configID {
			n++
		}
	}

	return i32(n)
}

func (m *Mock) CreateResolverQueryLogConfig(
	_ context.Context, in *driver.CreateQueryLogConfigInput,
) (*driver.QueryLogConfig, error) {
	if err := validateQLCDestination(in.DestinationARN); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if prior, ok := m.idempotentID("qlc", in.CreatorRequestID); ok {
		if c, found := m.qlcs.Get(prior); found {
			out := *c.Clone()

			return &out, nil
		}
	}

	id := idgen.GenerateID("rqlc-")
	c := &driver.QueryLogConfig{
		ID:               id,
		ARN:              m.arn("resolver-query-log-config/" + id),
		CreatorRequestID: in.CreatorRequestID,
		DestinationARN:   in.DestinationARN,
		Name:             in.Name,
		OwnerID:          m.opts.AccountID,
		ShareStatus:      shareStatusNotShared,
		Status:           qlcStatusCreated,
		CreatedAt:        m.now(),
	}
	m.qlcs.Set(id, c)
	m.rememberIdempotent("qlc", in.CreatorRequestID, id)

	if len(in.Tags) > 0 {
		m.tags.Set(c.ARN, copyTags(in.Tags))
	}

	out := *c.Clone()

	return &out, nil
}

func (m *Mock) GetResolverQueryLogConfig(_ context.Context, id string) (*driver.QueryLogConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	c, ok := m.qlcs.Get(id)
	if !ok {
		return nil, qlcNotFound(id)
	}

	out := *c.Clone()
	out.AssociationCount = m.countQLCAssocs(id)

	return &out, nil
}

func (m *Mock) DeleteResolverQueryLogConfig(_ context.Context, id string) (*driver.QueryLogConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	c, ok := m.qlcs.Get(id)
	if !ok {
		return nil, qlcNotFound(id)
	}

	m.qlcs.Delete(id)
	m.qlcPolicies.Delete(c.ARN)
	m.tags.Delete(c.ARN)

	out := *c.Clone()
	out.Status = qlcStatusDeleting

	return &out, nil
}

func (m *Mock) ListResolverQueryLogConfigs(_ context.Context, o driver.ListOptions) ([]driver.QueryLogConfig, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	view := func(c *driver.QueryLogConfig) driver.QueryLogConfig {
		out := cloneQLC(c)
		out.AssociationCount = m.countQLCAssocs(c.ID)

		return out
	}

	return listStore(m.qlcs, view, o, boundsDefault, qlcFilters)
}

func (m *Mock) AssociateResolverQueryLogConfig(
	_ context.Context, configID, resourceID string,
) (*driver.QueryLogConfigAssociation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.qlcs.Has(configID) {
		return nil, qlcNotFound(configID)
	}

	for _, a := range m.qlcAssocs.All() {
		if a.ResolverQueryLogConfigID == configID && a.ResourceID == resourceID {
			return nil, errors.Newf(errors.AlreadyExists,
				"query log config %q is already associated with resource %q", configID, resourceID)
		}
	}

	id := idgen.GenerateID("rqlca-")
	a := &driver.QueryLogConfigAssociation{
		ID:                       id,
		ResolverQueryLogConfigID: configID,
		ResourceID:               resourceID,
		Status:                   qlcAssocStatusActive,
		CreatedAt:                m.now(),
	}
	m.qlcAssocs.Set(id, a)

	out := *a.Clone()

	return &out, nil
}

func (m *Mock) DisassociateResolverQueryLogConfig(
	_ context.Context, configID, resourceID string,
) (*driver.QueryLogConfigAssociation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var found *driver.QueryLogConfigAssociation

	for _, a := range m.qlcAssocs.All() {
		if a.ResolverQueryLogConfigID == configID && a.ResourceID == resourceID {
			found = a

			break
		}
	}

	if found == nil {
		return nil, errors.Newf(errors.NotFound,
			"no query log config association for config %q and resource %q", configID, resourceID)
	}

	m.qlcAssocs.Delete(found.ID)

	out := *found.Clone()
	out.Status = qlcAssocStatusDeleting

	return &out, nil
}

func (m *Mock) GetResolverQueryLogConfigAssociation(
	_ context.Context, assocID string,
) (*driver.QueryLogConfigAssociation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	a, ok := m.qlcAssocs.Get(assocID)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "resolver query log config association %q not found", assocID)
	}

	out := *a.Clone()

	return &out, nil
}

func (m *Mock) ListResolverQueryLogConfigAssociations(
	_ context.Context, o driver.ListOptions,
) ([]driver.QueryLogConfigAssociation, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return listStore(m.qlcAssocs, cloneQLCAssoc, o, boundsDefault, qlcAssocFilters)
}

func (m *Mock) PutResolverQueryLogConfigPolicy(_ context.Context, arn, policy string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.qlcPolicies.Set(arn, policy)

	return nil
}

func (m *Mock) GetResolverQueryLogConfigPolicy(_ context.Context, arn string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	policy, _ := m.qlcPolicies.Get(arn)

	return policy, nil
}

func cloneQLC(x *driver.QueryLogConfig) driver.QueryLogConfig { return *x.Clone() }

func cloneQLCAssoc(x *driver.QueryLogConfigAssociation) driver.QueryLogConfigAssociation {
	return *x.Clone()
}
