package configservice

import (
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/configservice/driver"
)

const (
	maxTagKeyLen   = 128
	maxTagValueLen = 256
)

// validateTags enforces AWS tag constraints: key length <= 128, value length
// <= 256, and no reserved "aws:" key prefix.
func validateTags(tags map[string]string) error {
	for k, v := range tags {
		if k == "" || len(k) > maxTagKeyLen {
			return invalidParameter("tag key %q must be 1-%d characters", k, maxTagKeyLen)
		}

		if len(v) > maxTagValueLen {
			return invalidParameter("tag value for key %q must be at most %d characters", k, maxTagValueLen)
		}

		if strings.HasPrefix(strings.ToLower(k), "aws:") {
			return invalidParameter("tag key %q uses the reserved aws: prefix", k)
		}
	}

	return nil
}

// tagTarget abstracts the taggable resources resolved by ARN. tags is the
// resource's current, shared tag map; edit replaces it in one atomic edit of
// the resource.
type tagTarget struct {
	tags map[string]string
	edit func(fn func(map[string]string) (map[string]string, error)) error
}

// storeTarget is the tagTarget of v, stored under k in s. tagsOf picks a
// value's tag map.
func storeTarget[V any](s *memstore.Store[V], k string, v V, tagsOf func(V) *map[string]string) *tagTarget {
	return &tagTarget{
		tags: *tagsOf(v),
		edit: func(fn func(map[string]string) (map[string]string, error)) error {
			_, err := s.Mutate(k, func(p *V) error {
				t := tagsOf(*p)

				next, err := fn(*t)
				if err != nil {
					return err
				}

				*t = next

				return nil
			})

			return err
		},
	}
}

// resolveTagTarget finds the taggable resource with the given ARN.
func (m *Mock) resolveTagTarget(arn string) (*tagTarget, bool) {
	finders := []func(string) (*tagTarget, bool){
		m.recorderTarget, m.ruleTarget, m.aggregatorTarget, m.channelTarget,
		m.packTarget, m.storedQueryTarget, m.orgRuleTarget, m.orgPackTarget,
	}

	for _, find := range finders {
		if t, ok := find(arn); ok {
			return t, true
		}
	}

	return nil, false
}

func (m *Mock) recorderTarget(arn string) (*tagTarget, bool) {
	for k, v := range m.recorders.All() {
		if v.rec.Arn == arn {
			return storeTarget(m.recorders, k, v, func(x *recorderData) *map[string]string { return &x.rec.Tags }), true
		}
	}

	return nil, false
}

func (m *Mock) ruleTarget(arn string) (*tagTarget, bool) {
	for k, v := range m.rules.All() {
		if v.rule.ConfigRuleArn == arn {
			return storeTarget(m.rules, k, v, func(x *ruleData) *map[string]string { return &x.rule.Tags }), true
		}
	}

	return nil, false
}

func (m *Mock) aggregatorTarget(arn string) (*tagTarget, bool) {
	for k, v := range m.aggregators.All() {
		if v.agg.Arn == arn {
			return storeTarget(m.aggregators, k, v, func(x *aggData) *map[string]string { return &x.agg.Tags }), true
		}
	}

	return nil, false
}

func (m *Mock) channelTarget(arn string) (*tagTarget, bool) {
	for k, v := range m.channels.All() {
		if v.ch.Arn == arn {
			return storeTarget(m.channels, k, v, func(x *channelData) *map[string]string { return &x.ch.Tags }), true
		}
	}

	return nil, false
}

func (m *Mock) packTarget(arn string) (*tagTarget, bool) {
	for k, v := range m.packs.All() {
		if v.pack.ConformancePackArn == arn {
			return storeTarget(m.packs, k, v, func(x *packData) *map[string]string { return &x.pack.Tags }), true
		}
	}

	return nil, false
}

func (m *Mock) storedQueryTarget(arn string) (*tagTarget, bool) {
	for k, v := range m.storedQuery.All() {
		if v.QueryArn == arn {
			return storeTarget(m.storedQuery, k, v, func(x *driver.StoredQuery) *map[string]string { return &x.Tags }), true
		}
	}

	return nil, false
}

func (m *Mock) orgRuleTarget(arn string) (*tagTarget, bool) {
	for k, v := range m.orgRules.All() {
		if v.Arn == arn {
			return storeTarget(m.orgRules, k, v, func(x *driver.OrganizationConfigRule) *map[string]string { return &x.Tags }), true
		}
	}

	return nil, false
}

func (m *Mock) orgPackTarget(arn string) (*tagTarget, bool) {
	for k, v := range m.orgPacks.All() {
		if v.Arn == arn {
			return storeTarget(m.orgPacks, k, v, func(x *driver.OrganizationConformancePack) *map[string]string { return &x.Tags }), true
		}
	}

	return nil, false
}

// TagResource adds or overwrites tags on a Config resource, enforcing the tag
// cap. Validation happens before mutation.
func (m *Mock) TagResource(_ context.Context, arn string, tags map[string]string) error {
	if len(tags) == 0 {
		return validation("Tags must not be empty")
	}

	if err := validateTags(tags); err != nil {
		return err
	}

	t, ok := m.resolveTagTarget(arn)
	if !ok {
		return tagged(driver.ExResourceNotFound, notFoundCode, "no taggable resource with ARN %q", arn)
	}

	return t.edit(func(cur map[string]string) (map[string]string, error) {
		return mergeTags(cur, tags)
	})
}

// UntagResource removes tags by key.
func (m *Mock) UntagResource(_ context.Context, arn string, tagKeys []string) error {
	t, ok := m.resolveTagTarget(arn)
	if !ok {
		return tagged(driver.ExResourceNotFound, notFoundCode, "no taggable resource with ARN %q", arn)
	}

	return t.edit(func(cur map[string]string) (map[string]string, error) {
		out := copyTags(cur)

		for _, k := range tagKeys {
			delete(out, k)
		}

		return out, nil
	})
}

// ListTagsForResource returns a copy of a resource's tags, paginated by key.
func (m *Mock) ListTagsForResource(
	_ context.Context, arn string, page driver.Page,
) (tags map[string]string, nextToken string, err error) {
	t, ok := m.resolveTagTarget(arn)
	if !ok {
		return nil, "", tagged(driver.ExResourceNotFound, notFoundCode, "no taggable resource with ARN %q", arn)
	}

	out := copyTags(t.tags)

	// Pagination over an unordered map isn't meaningful for tags; Config returns
	// all tags in one page. NextToken is honored for validity but yields all.
	if page.NextToken != "" {
		return nil, "", invalidNextToken(page.NextToken)
	}

	return out, "", nil
}
