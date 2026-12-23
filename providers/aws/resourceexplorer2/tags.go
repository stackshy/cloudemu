package resourceexplorer2

import (
	"context"
	"maps"
)

// tagged returns the current tags of the Region's index or view with the given
// ARN and a function that replaces them. The caller holds the lock.
func (m *Mock) tagged(arn string) (tags map[string]string, set func(map[string]string), err error) {
	st := m.state()

	if v, ok := st.Views[arn]; ok {
		return v.Tags, func(t map[string]string) { v.Tags = t }, nil
	}

	if idx := st.Index; idx != nil && idx.ARN == arn {
		return idx.Tags, func(t map[string]string) { idx.Tags = t }, nil
	}

	return nil, nil, notFound("resource not found: %s", arn)
}

// TagResource adds tags to an index or view, overwriting existing keys.
func (m *Mock) TagResource(_ context.Context, arn string, tags map[string]string) error {
	m.reg.mu.Lock()
	defer m.reg.mu.Unlock()

	cur, set, err := m.tagged(arn)
	if err != nil {
		return err
	}

	merged := make(map[string]string, len(cur)+len(tags))
	maps.Copy(merged, cur)
	maps.Copy(merged, tags)

	if err := validateTags(merged); err != nil {
		return err
	}

	set(merged)

	return nil
}

// UntagResource removes tag keys from an index or view.
func (m *Mock) UntagResource(_ context.Context, arn string, keys []string) error {
	m.reg.mu.Lock()
	defer m.reg.mu.Unlock()

	cur, _, err := m.tagged(arn)
	if err != nil {
		return err
	}

	for _, k := range keys {
		delete(cur, k)
	}

	return nil
}

// ListTagsForResource returns the tags of an index or view.
func (m *Mock) ListTagsForResource(_ context.Context, arn string) (map[string]string, error) {
	m.reg.mu.RLock()
	defer m.reg.mu.RUnlock()

	cur, _, err := m.tagged(arn)

	return maps.Clone(cur), err
}
