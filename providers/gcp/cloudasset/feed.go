package cloudasset

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/gcperr"
	"github.com/stackshy/cloudemu/v2/services/cloudasset/driver"
)

const projectsPrefix = "projects/"

func feedNotFound(name string) error {
	return cerrors.Newf(cerrors.NotFound, "feed not found: %s", name)
}

// byProjectID returns a parent or feed name with a project number replaced by
// the ID of the project, the form the feeds are stored under.
func (m *Mock) byProjectID(name string) string {
	project, ok := strings.CutPrefix(name, projectsPrefix)
	if !ok {
		return name
	}

	number, _, _ := strings.Cut(project, "/")

	id, ok := m.projectID(number)
	if !ok {
		return name
	}

	return projectsPrefix + id + strings.TrimPrefix(project, number)
}

// checkFeed refuses a feed without the fields Cloud Asset requires: a Pub/Sub
// topic to publish to, and the assets to watch.
// https://cloud.google.com/asset-inventory/docs/reference/rest/v1/feeds
func checkFeed(f *driver.Feed) error {
	if feedTopic(f.FeedOutputConfig["pubsubDestination"]) == "" {
		return gcperr.Invalid("feed.feed_output_config.pubsub_destination.topic is required")
	}

	if len(f.AssetNames) == 0 && len(f.AssetTypes) == 0 {
		return gcperr.Invalid("feed needs asset_names or asset_types")
	}

	return nil
}

// feedTopic is the topic of a Pub/Sub destination, which a Go caller may give
// as either kind of map.
func feedTopic(destination any) string {
	switch d := destination.(type) {
	case map[string]any:
		topic, _ := d["topic"].(string)
		return topic
	case map[string]string:
		return d["topic"]
	default:
		return ""
	}
}

// CreateFeed stores feed under its name.
func (m *Mock) CreateFeed(_ context.Context, feed *driver.Feed) (*driver.Feed, error) {
	if strings.HasSuffix(feed.Name, "/feeds/") {
		return nil, gcperr.MissingID("feeds")
	}

	if err := checkFeed(feed); err != nil {
		return nil, err
	}

	created := feed.Clone()
	created.Name = m.byProjectID(feed.Name)

	if !m.feeds.SetIfAbsent(created.Name, created.Clone()) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "feed already exists: %s", feed.Name)
	}

	return &created, nil
}

// GetFeed returns the named feed.
func (m *Mock) GetFeed(_ context.Context, name string) (*driver.Feed, error) {
	f, ok := m.feeds.Get(m.byProjectID(name))
	if !ok {
		return nil, feedNotFound(name)
	}

	f = f.Clone()

	return &f, nil
}

// ListFeeds returns the feeds of parent, sorted by name.
func (m *Mock) ListFeeds(_ context.Context, parent string) ([]driver.Feed, error) {
	prefix := m.byProjectID(parent) + "/feeds/"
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

	found, err := m.feeds.Mutate(m.byProjectID(name), func(f *driver.Feed) error {
		applyPatch(f, patch)
		*f = f.Clone() // the state keeps no memory of the caller's patch
		updated = f.Clone()

		return checkFeed(f) // a refused patch leaves the feed as it was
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
	if !m.feeds.Delete(m.byProjectID(name)) {
		return feedNotFound(name)
	}

	return nil
}
