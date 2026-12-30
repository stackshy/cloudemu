package cloudfront

import (
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/cloudfront/driver"
)

// The first and the third field of a CloudFront ARN.
const (
	arnScheme  = "arn"
	arnService = "cloudfront"
)

// taggedName returns the name at the end of arn when arn is one of a resource
// of this account whose resource part starts with prefix, or "". The API answers
// that an ARN of another account names no resource.
func (m *Mock) taggedName(arn, prefix string) string {
	const fields = 6 // arn, partition, service, region, account, resource

	parts := strings.SplitN(arn, ":", fields)
	if len(parts) != fields || parts[0] != arnScheme || parts[1] == "" || parts[2] != arnService ||
		parts[3] != "" || parts[4] != m.accountID() {
		return ""
	}

	name, ok := strings.CutPrefix(parts[5], prefix)
	if !ok || strings.ContainsAny(name, "/:") {
		return ""
	}

	return name
}

// ListTagsForResource returns the tags on the distribution or function named by arn.
func (m *Mock) ListTagsForResource(_ context.Context, arn string) (map[string]string, error) {
	if name := m.taggedName(arn, functionARNPrefix); name != "" {
		rec, ok := m.functions.Get(name)
		if !ok {
			return nil, driver.ErrNoSuchResource
		}

		return cloneTags(rec.Tags), nil
	}

	dist, err := m.distByARN(arn)
	if err != nil {
		return nil, err
	}

	return cloneTags(dist.Tags), nil
}

// TagResource merges tags onto the distribution or function named by arn.
func (m *Mock) TagResource(_ context.Context, arn string, tags map[string]string) error {
	return m.updateTags(arn, func(cur map[string]string) map[string]string {
		if cur == nil {
			cur = map[string]string{}
		}

		for k, v := range tags {
			cur[k] = v
		}

		return cur
	})
}

// UntagResource removes the named tag keys from the distribution or function named by arn.
func (m *Mock) UntagResource(_ context.Context, arn string, keys []string) error {
	return m.updateTags(arn, func(cur map[string]string) map[string]string {
		for _, k := range keys {
			delete(cur, k)
		}

		return cur
	})
}

// updateTags rewrites the tag map of the distribution or function named by arn.
func (m *Mock) updateTags(arn string, change func(map[string]string) map[string]string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if name := m.taggedName(arn, functionARNPrefix); name != "" {
		rec, ok := m.functions.Get(name)
		if !ok {
			return driver.ErrNoSuchResource
		}

		rec.Tags = change(cloneTags(rec.Tags))
		m.functions.Set(name, rec)

		return nil
	}

	id := m.taggedName(arn, arnResourcePrefix)

	dist, ok := m.dists.Get(id)
	if !ok {
		return driver.ErrNoSuchResource
	}

	dist.Tags = change(cloneTags(dist.Tags))
	m.dists.Set(id, dist)

	return nil
}

// distByARN resolves a distribution from its ARN for a tagging operation. The
// tagging API is resource-type-agnostic, so a miss is NoSuchResource, not the
// distribution-specific NoSuchDistribution.
func (m *Mock) distByARN(arn string) (driver.Distribution, error) {
	dist, ok := m.dists.Get(m.taggedName(arn, arnResourcePrefix))
	if !ok {
		return driver.Distribution{}, driver.ErrNoSuchResource
	}

	return dist, nil
}
