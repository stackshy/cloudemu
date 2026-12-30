package emr

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

// AddTags upserts tags on a driver.Cluster by key (AddTags). terraform-provider-aws
// calls this to reconcile driver.Tag changes on an existing driver.Cluster.
func (s *Mock) AddTags(_ context.Context, clusterID string, tags []driver.TagInput) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	c, ok := s.clusterCopy(clusterID)
	if !ok {
		return notFound(clusterID)
	}
	defer s.saveCluster(c)

	for _, t := range tags {
		setTag(c, deref(t.Key), deref(t.Value))
	}

	return nil
}

// RemoveTags deletes tags from a driver.Cluster by key (RemoveTags).
func (s *Mock) RemoveTags(_ context.Context, clusterID string, keys []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	c, ok := s.clusterCopy(clusterID)
	if !ok {
		return notFound(clusterID)
	}
	defer s.saveCluster(c)

	for _, k := range keys {
		deleteTag(c, k)
	}

	return nil
}

// setTag upserts a single driver.Tag, replacing the value when the key already exists.
func setTag(c *driver.Cluster, key, value string) {
	for i := range c.Tags {
		if c.Tags[i].Key == key {
			c.Tags[i].Value = value

			return
		}
	}

	c.Tags = append(c.Tags, driver.Tag{Key: key, Value: value})
}

// deleteTag removes a driver.Tag by key, if present.
func deleteTag(c *driver.Cluster, key string) {
	for i := range c.Tags {
		if c.Tags[i].Key == key {
			c.Tags = append(c.Tags[:i], c.Tags[i+1:]...)

			return
		}
	}
}
