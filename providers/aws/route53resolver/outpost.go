package route53resolver

import (
	"context"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/route53resolver/driver"
)

func outpostNotFound(id string) error {
	return errors.Newf(errors.NotFound, "outpost resolver %q not found", id)
}

func (m *Mock) CreateOutpostResolver(
	_ context.Context, in *driver.CreateOutpostResolverInput,
) (*driver.OutpostResolver, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if prior, ok := m.idempotentID("outpost", in.CreatorRequestID); ok {
		if o, found := m.outposts.Get(prior); found {
			out := *o.Clone()

			return &out, nil
		}
	}

	id := idgen.GenerateID("rslvr-op-")
	o := &driver.OutpostResolver{
		ID:                    id,
		ARN:                   m.arn("outpost-resolver/" + id),
		Name:                  in.Name,
		CreatorRequestID:      in.CreatorRequestID,
		OutpostARN:            in.OutpostARN,
		PreferredInstanceType: in.PreferredInstanceType,
		InstanceCount:         in.InstanceCount,
		Status:                statusOperational,
		CreatedAt:             m.now(),
		ModifiedAt:            m.now(),
	}
	m.outposts.Set(id, o)
	m.rememberIdempotent("outpost", in.CreatorRequestID, id)

	if len(in.Tags) > 0 {
		m.tags.Set(o.ARN, copyTags(in.Tags))
	}

	out := *o.Clone()

	return &out, nil
}

func (m *Mock) GetOutpostResolver(_ context.Context, id string) (*driver.OutpostResolver, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	o, ok := m.outposts.Get(id)
	if !ok {
		return nil, outpostNotFound(id)
	}

	out := *o.Clone()

	return &out, nil
}

func (m *Mock) UpdateOutpostResolver(
	_ context.Context, in *driver.UpdateOutpostResolverInput,
) (*driver.OutpostResolver, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var out driver.OutpostResolver

	if found, _ := m.outposts.Mutate(in.ID, func(p **driver.OutpostResolver) error {
		o := *p
		if in.Name != nil {
			o.Name = *in.Name
		}

		if in.PreferredInstanceType != nil {
			o.PreferredInstanceType = *in.PreferredInstanceType
		}

		if in.InstanceCount != nil {
			o.InstanceCount = *in.InstanceCount
		}

		o.ModifiedAt = m.now()
		out = *o.Clone()

		return nil
	}); !found {
		return nil, outpostNotFound(in.ID)
	}

	return &out, nil
}

func (m *Mock) DeleteOutpostResolver(_ context.Context, id string) (*driver.OutpostResolver, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	o, ok := m.outposts.Get(id)
	if !ok {
		return nil, outpostNotFound(id)
	}

	m.outposts.Delete(id)
	m.tags.Delete(o.ARN)

	out := *o.Clone()
	out.Status = statusDeleting

	return &out, nil
}

func (m *Mock) ListOutpostResolvers(_ context.Context, o driver.ListOptions) ([]driver.OutpostResolver, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return paginate(sortedValues(m.outposts.All(), cloneOutpost), o, boundsDefault)
}

func cloneOutpost(x *driver.OutpostResolver) driver.OutpostResolver { return *x.Clone() }
