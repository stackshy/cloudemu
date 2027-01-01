package resourceexplorer2

import (
	"context"
	"maps"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// tagOwner returns the tags of the region's index or view with the given ARN
// and a function that replaces them. The caller holds the lock.
func (m *Mock) tagOwner(arn string) (tags map[string]string, set func(map[string]string), err error) {
	st := m.state()

	if v, ok := st.Views[arn]; ok {
		return v.Tags, func(t map[string]string) { v.Tags = t }, nil
	}

	if idx := st.Index; idx != nil && idx.ARN == arn {
		return idx.Tags, func(t map[string]string) { idx.Tags = t }, nil
	}

	return nil, nil, cerrors.Newf(cerrors.NotFound, "resource not found: %s", arn)
}

// ListTagsForResource returns a copy of the tags of the view or index with the given ARN.
func (m *Mock) ListTagsForResource(_ context.Context, arn string) (map[string]string, error) {
	m.reg.mu.RLock()
	defer m.reg.mu.RUnlock()

	tags, _, err := m.tagOwner(arn)
	if err != nil {
		return nil, err
	}

	return copyTags(tags), nil
}

// TagResource merges tags onto a view or index.
func (m *Mock) TagResource(_ context.Context, arn string, tags map[string]string) error {
	m.reg.mu.Lock()
	defer m.reg.mu.Unlock()

	cur, set, err := m.tagOwner(arn)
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

// UntagResource removes tag keys from a view or index.
func (m *Mock) UntagResource(_ context.Context, arn string, keys []string) error {
	m.reg.mu.Lock()
	defer m.reg.mu.Unlock()

	cur, set, err := m.tagOwner(arn)
	if err != nil {
		return err
	}

	left := copyTags(cur)
	for _, k := range keys {
		delete(left, k)
	}

	set(left)

	return nil
}

func copyTags(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}

	return maps.Clone(m)
}
