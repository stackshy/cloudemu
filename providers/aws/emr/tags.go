package emr

import (
	"context"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

// AddTags upserts tags on a cluster or Studio by key (AddTags). terraform-provider-aws
// calls this to reconcile driver.Tag changes on an existing driver.Cluster.
func (s *Mock) AddTags(ctx context.Context, resourceID string, tags []driver.TagInput) error {
	_, _, done := s.begin(ctx)
	defer done()

	return s.updateTags(resourceID, func(current []driver.Tag) []driver.Tag {
		for _, t := range tags {
			current = setTag(current, deref(t.Key), deref(t.Value))
		}

		return current
	})
}

// RemoveTags deletes tags from a cluster or Studio by key (RemoveTags).
func (s *Mock) RemoveTags(ctx context.Context, resourceID string, keys []string) error {
	_, _, done := s.begin(ctx)
	defer done()

	return s.updateTags(resourceID, func(current []driver.Tag) []driver.Tag {
		return slices.DeleteFunc(current, func(t driver.Tag) bool { return slices.Contains(keys, t.Key) })
	})
}

// updateTags applies change to the tags of a cluster or a Studio. The caller
// holds the provider mutex.
func (s *Mock) updateTags(resourceID string, change func([]driver.Tag) []driver.Tag) error {
	if strings.HasPrefix(resourceID, studioIDPrefix) {
		st := s.studio(resourceID)
		if st == nil {
			return studioNotFound()
		}

		st.Tags = change(st.Tags)

		return nil
	}

	c, ok := s.clusterCopy(resourceID)
	if !ok {
		return notFound(resourceID)
	}

	c.Tags = change(c.Tags)
	s.saveCluster(c)

	return nil
}

// setTag upserts a single tag, replacing the value when the key already exists.
func setTag(tags []driver.Tag, key, value string) []driver.Tag {
	for i := range tags {
		if tags[i].Key == key {
			tags[i].Value = value

			return tags
		}
	}

	return append(tags, driver.Tag{Key: key, Value: value})
}
