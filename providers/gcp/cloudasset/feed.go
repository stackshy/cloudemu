package cloudasset

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cloudasset/driver"
)

func feedNotFound(name string) error {
	return cerrors.Newf(cerrors.NotFound, "feed not found: %s", name)
}

// CreateFeed stores feed under its name.
func (m *Mock) CreateFeed(_ context.Context, feed *driver.Feed) (*driver.Feed, error) {
	created := feed.Clone()

	if !m.feeds.SetIfAbsent(feed.Name, feed.Clone()) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "feed already exists: %s", feed.Name)
	}

	return &created, nil
}

// GetFeed returns the named feed.
func (m *Mock) GetFeed(_ context.Context, name string) (*driver.Feed, error) {
	f, ok := m.feeds.Get(name)
	if !ok {
		return nil, feedNotFound(name)
	}

	f = f.Clone()

	return &f, nil
}

// ListFeeds returns the feeds of parent, sorted by name.
func (m *Mock) ListFeeds(_ context.Context, parent string) ([]driver.Feed, error) {
	prefix := parent + "/feeds/"
	out := []driver.Feed{}

	for _, f := range m.feeds.SortedValues() {
		if strings.HasPrefix(f.Name, prefix) {
			out = append(out, f.Clone())
		}
	}

	return out, nil
}

// UpdateFeed applies patch to the named feed.
func (m *Mock) UpdateFeed(_ context.Context, name string, patch *driver.FeedPatch) (*driver.Feed, error) {
	var updated driver.Feed

	found, err := m.feeds.Mutate(name, func(f *driver.Feed) error {
		applyPatch(f, patch)
		*f = f.Clone() // the state keeps no memory of the caller's patch
		updated = f.Clone()

		return nil
	})
	if err != nil {
		return nil, err
	}

	if !found {
		return nil, feedNotFound(name)
	}

	return &updated, nil
}

func applyPatch(f *driver.Feed, patch *driver.FeedPatch) {
	if patch.AssetNames != nil {
		f.AssetNames = patch.AssetNames
	}

	if patch.AssetTypes != nil {
		f.AssetTypes = patch.AssetTypes
	}

	if patch.ContentType != nil {
		f.ContentType = *patch.ContentType
	}

	if patch.Labels != nil {
		f.Labels = patch.Labels
	}

	if patch.FeedOutputConfig != nil {
		f.FeedOutputConfig = patch.FeedOutputConfig
	}

	if patch.Condition != nil {
		f.Condition = patch.Condition
	}
}

// DeleteFeed removes the named feed.
func (m *Mock) DeleteFeed(_ context.Context, name string) error {
	if !m.feeds.Delete(name) {
		return feedNotFound(name)
	}

	return nil
}
