package quota

import (
	"context"
	"maps"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// maxTags is the number of tags one applied quota can have.
const maxTags = 50

// Tags returns the tags of a quota. A quota without an applied value has none.
func (r *Registry) Tags(serviceCode, quotaCode string) (map[string]string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	k := key(serviceCode, quotaCode)
	if _, ok := r.quotas[k]; !ok {
		return nil, notFound(serviceCode, quotaCode)
	}

	return maps.Clone(r.tags[k]), nil
}

// Tag adds tags to an applied quota, replacing the values of keys it already
// has. AWS only tags applied quotas, so a quota still at its default value is
// not found. Going over 50 tags fails with ResourceExhausted and adds nothing.
func (r *Registry) Tag(serviceCode, quotaCode string, tags map[string]string) error {
	r.settle(context.Background())

	r.mu.Lock()
	defer r.mu.Unlock()

	k := key(serviceCode, quotaCode)

	q, ok := r.quotas[k]
	if !ok {
		return notFound(serviceCode, quotaCode)
	}

	if q.Value == q.DefaultValue && len(r.resources[k]) == 0 {
		return cerrors.Newf(cerrors.NotFound,
			"quota %s for service %s has no applied value; a quota with its default value cannot be tagged", quotaCode, serviceCode)
	}

	merged := make(map[string]string, len(r.tags[k])+len(tags))
	maps.Copy(merged, r.tags[k])
	maps.Copy(merged, tags)

	if len(merged) > maxTags {
		return cerrors.Newf(cerrors.ResourceExhausted, "a quota can have at most %d tags", maxTags)
	}

	r.tags[k] = merged

	return nil
}

// Untag removes tags from a quota. Keys it does not have are ignored.
func (r *Registry) Untag(serviceCode, quotaCode string, keys []string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	k := key(serviceCode, quotaCode)
	if _, ok := r.quotas[k]; !ok {
		return notFound(serviceCode, quotaCode)
	}

	for _, name := range keys {
		delete(r.tags[k], name)
	}

	return nil
}
