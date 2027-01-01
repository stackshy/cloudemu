package servicequotas

import (
	"context"
	"maps"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/servicequotas/driver"
)

const (
	// maxTags is the number of tags one applied quota can have.
	maxTags = 50

	reservedTagPrefix = "aws:"

	memberTags    = "tags"
	memberTagKeys = "tagKeys"
)

// keyFromARN returns the quotaKey of a quota ARN of this account and Region.
func (m *Mock) keyFromARN(arn string) (string, error) {
	if err := validate(resourceARN(arn)); err != nil {
		return "", err
	}

	k, ok := strings.CutPrefix(arn, idgen.AWSARN(arnService, m.opts.Region, m.opts.AccountID, ""))
	if !ok {
		return "", noQuotaWithARN(arn)
	}

	return k, nil
}

func noQuotaWithARN(arn string) error {
	return cerrors.Newf(cerrors.NotFound, "no quota with ARN %s", arn)
}

// quotaByKey returns the quota with this quotaKey. The caller holds mu.
func (m *Mock) quotaByKey(k, arn string) (driver.Quota, error) {
	service, code, _ := strings.Cut(k, "/")

	q, err := m.quota(service, code)
	if err != nil {
		return q, noQuotaWithARN(arn)
	}

	return q, nil
}

// ListTagsForResource returns the tags of a quota ordered by key. A quota
// without an applied value has none.
func (m *Mock) ListTagsForResource(_ context.Context, resourceARN string) ([]driver.Tag, error) {
	k, err := m.keyFromARN(resourceARN)
	if err != nil {
		return nil, err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	if _, err := m.quotaByKey(k, resourceARN); err != nil {
		return nil, err
	}

	tags := m.tags[k]
	out := make([]driver.Tag, 0, len(tags))

	for _, name := range slices.Sorted(maps.Keys(tags)) {
		value := tags[name]
		out = append(out, driver.Tag{Key: name, Value: &value})
	}

	return out, nil
}

// TagResource adds tags to an applied quota, replacing the values of keys it
// already has. AWS only tags applied quotas, so a quota still at its default
// value is not found. Going over 50 tags adds nothing.
func (m *Mock) TagResource(ctx context.Context, resourceARN string, tags []driver.Tag) error {
	k, err := m.keyFromARN(resourceARN)
	if err != nil {
		return err
	}

	added, err := tagMap(tags)
	if err != nil {
		return err
	}

	m.settle(ctx)

	m.mu.Lock()
	defer m.mu.Unlock()

	q, err := m.quotaByKey(k, resourceARN)
	if err != nil {
		return err
	}

	if q.Value == q.DefaultValue && len(m.resources[k]) == 0 {
		return cerrors.Newf(cerrors.NotFound,
			"quota %s for service %s has no applied value; a quota with its default value cannot be tagged", q.QuotaCode, q.ServiceCode)
	}

	merged := make(map[string]string, len(m.tags[k])+len(added))
	maps.Copy(merged, m.tags[k])
	maps.Copy(merged, added)

	if len(merged) > maxTags {
		return cerrors.NewReasonf(cerrors.ResourceExhausted, driver.ReasonTooManyTags, "a quota can have at most %d tags", maxTags)
	}

	m.tags[k] = merged

	return nil
}

// tagMap checks tags and returns them as a map.
func tagMap(tags []driver.Tag) (map[string]string, error) {
	if len(tags) == 0 {
		return nil, validate(constraint{field: memberTags, value: quoted("[]"), failure: failEmpty})
	}

	out := make(map[string]string, len(tags))

	for i, t := range tags {
		if err := validate(tagKey(i, t.Key), tagValue(i, t.Value)); err != nil {
			return nil, err
		}

		if strings.HasPrefix(strings.ToLower(t.Key), reservedTagPrefix) {
			return nil, cerrors.NewReason(cerrors.InvalidArgument, driver.ReasonTagPolicyViolation,
				"The specified tag is a reserved word and cannot be used: "+t.Key)
		}

		out[t.Key] = *t.Value
	}

	return out, nil
}

// UntagResource removes tags from a quota. Keys it does not have are ignored.
func (m *Mock) UntagResource(_ context.Context, resourceARN string, tagKeys []string) error {
	k, err := m.keyFromARN(resourceARN)
	if err != nil {
		return err
	}

	if tagKeys == nil {
		return validate(constraint{field: memberTagKeys, value: null, failure: failNull})
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, err := m.quotaByKey(k, resourceARN); err != nil {
		return err
	}

	for _, name := range tagKeys {
		delete(m.tags[k], name)
	}

	if len(m.tags[k]) == 0 {
		delete(m.tags, k)
	}

	return nil
}
