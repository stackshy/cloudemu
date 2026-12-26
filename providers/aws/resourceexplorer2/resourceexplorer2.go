// Package resourceexplorer2 is the in-memory AWS Resource Explorer: the views,
// the index and the default view of one region. The wire handler serves them
// and runs searches against the resource discovery engine.
package resourceexplorer2

import (
	"context"
	"maps"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/resourceexplorer2/driver"
)

const (
	arnService     = "resource-explorer-2"
	maxTags        = 50
	maxTagKeyLen   = 128
	maxTagValueLen = 256
)

var _ driver.ResourceExplorer = (*Mock)(nil)

// Mock is the in-memory Resource Explorer state of one region.
type Mock struct {
	mu        sync.RWMutex
	clock     config.Clock
	accountID string
	region    string

	views       map[string]*driver.View  // keyed by view ARN
	indexes     map[string]*driver.Index // keyed by region
	defaultView string                   // view ARN, empty when none
}

// New returns the state of opts' region with its LOCAL index already made:
// real Resource Explorer needs an index before Search works, and SDK clients
// expect one without calling CreateIndex.
func New(opts *config.Options) *Mock {
	m := &Mock{clock: opts.Clock, accountID: opts.AccountID, region: opts.Region}
	m.reset()

	return m
}

func (m *Mock) reset() {
	m.views = map[string]*driver.View{}
	m.indexes = map[string]*driver.Index{}
	m.defaultView = ""
	m.indexes[m.region] = m.newIndex()
}

// ListTagsForResource returns a copy of the tags of the view or index with the given ARN.
func (m *Mock) ListTagsForResource(_ context.Context, arn string) (map[string]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	tags, _, err := m.tagOwner(arn)
	if err != nil {
		return nil, err
	}

	return copyTags(tags), nil
}

// TagResource merges tags onto a view or index.
func (m *Mock) TagResource(_ context.Context, arn string, tags map[string]string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	cur, set, err := m.tagOwner(arn)
	if err != nil {
		return err
	}

	merged := copyTags(cur)
	if merged == nil {
		merged = map[string]string{}
	}

	maps.Copy(merged, tags)

	if err := validateTags(merged); err != nil {
		return err
	}

	set(merged)

	return nil
}

// UntagResource removes tag keys from a view or index.
func (m *Mock) UntagResource(_ context.Context, arn string, keys []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	cur, set, err := m.tagOwner(arn)
	if err != nil {
		return err
	}

	merged := copyTags(cur)
	for _, k := range keys {
		delete(merged, k)
	}

	set(merged)

	return nil
}

// tagOwner returns the tags of the view or index with the given ARN and a
// function that replaces them. The caller holds m.mu.
func (m *Mock) tagOwner(arn string) (tags map[string]string, set func(map[string]string), err error) {
	if v, ok := m.views[arn]; ok {
		return v.Tags, func(t map[string]string) { v.Tags = t }, nil
	}

	for _, idx := range m.indexes {
		if idx.ARN == arn {
			return idx.Tags, func(t map[string]string) { idx.Tags = t }, nil
		}
	}

	return nil, nil, cerrors.Newf(cerrors.NotFound, "resource not found: %s", arn)
}

func validateTags(tags map[string]string) error {
	if len(tags) > maxTags {
		return cerrors.New(cerrors.InvalidArgument, "a resource can have at most 50 tags")
	}

	for k, v := range tags {
		if k == "" || len(k) > maxTagKeyLen {
			return cerrors.New(cerrors.InvalidArgument, "tag keys must be 1 to 128 characters")
		}

		if len(v) > maxTagValueLen {
			return cerrors.New(cerrors.InvalidArgument, "tag values must be at most 256 characters")
		}
	}

	return nil
}

func copyTags(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}

	return maps.Clone(m)
}

// clonePtr returns a pointer to a copy of v.
func clonePtr[T interface{ Clone() T }](v T) *T {
	c := v.Clone()

	return &c
}
