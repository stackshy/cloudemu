// Package cloudasset is the in-memory backend for Cloud Asset Inventory
// feeds. Asset search and history read the other services through the
// resource discovery engine and keep no state; the feeds a client creates do,
// so they live here and are saved with the GCP provider.
package cloudasset

import (
	"maps"
	"slices"
	"strings"
	"sync"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// Feed is one asset feed, keyed by its full name (projects/X/feeds/Y).
type Feed struct {
	Name        string            `json:"name"`
	AssetNames  []string          `json:"assetNames,omitempty"`
	AssetTypes  []string          `json:"assetTypes,omitempty"`
	ContentType string            `json:"contentType,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
	FeedOutput  map[string]any    `json:"feedOutputConfig,omitempty"`
	Condition   map[string]any    `json:"condition,omitempty"`
}

// clone returns a deep copy, so a caller can read or change it after the
// lock is released.
func (f *Feed) clone() *Feed {
	cp := *f
	cp.AssetNames = slices.Clone(f.AssetNames)
	cp.AssetTypes = slices.Clone(f.AssetTypes)
	cp.Labels = maps.Clone(f.Labels)
	cp.FeedOutput = cloneObject(f.FeedOutput)
	cp.Condition = cloneObject(f.Condition)

	return &cp
}

func cloneObject(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}

	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = cloneValue(v)
	}

	return out
}

func cloneValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		return cloneObject(t)
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = cloneValue(e)
		}

		return out
	default:
		return v
	}
}

// Mock holds the asset feeds.
//
//cloudemu:nointercept H1-def-driverless-providers: no driver interface
type Mock struct {
	mu    sync.RWMutex
	feeds map[string]*Feed
}

// New returns an empty Cloud Asset backend.
func New() *Mock {
	return &Mock{feeds: map[string]*Feed{}}
}

// CreateFeed stores f under f.Name.
func (m *Mock) CreateFeed(f *Feed) (*Feed, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.feeds[f.Name]; ok {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "feed already exists: %s", f.Name)
	}

	m.feeds[f.Name] = f.clone()

	return f.clone(), nil
}

// GetFeed returns a copy of the named feed.
func (m *Mock) GetFeed(name string) (*Feed, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	f, ok := m.feeds[name]
	if !ok {
		return nil, feedNotFound(name)
	}

	return f.clone(), nil
}

// ListFeeds returns copies of the feeds under parent, sorted by name.
func (m *Mock) ListFeeds(parent string) []*Feed {
	prefix := parent + "/feeds/"

	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]*Feed, 0)

	for _, name := range slices.Sorted(maps.Keys(m.feeds)) {
		if strings.HasPrefix(name, prefix) {
			out = append(out, m.feeds[name].clone())
		}
	}

	return out
}

// UpdateFeed applies change to a copy of the named feed and stores it. The
// name stays the feed's own.
func (m *Mock) UpdateFeed(name string, change func(*Feed)) (*Feed, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	f, ok := m.feeds[name]
	if !ok {
		return nil, feedNotFound(name)
	}

	next := f.clone()
	change(next)
	next.Name = name
	m.feeds[name] = next

	return next.clone(), nil
}

// DeleteFeed removes the named feed.
func (m *Mock) DeleteFeed(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.feeds[name]; !ok {
		return feedNotFound(name)
	}

	delete(m.feeds, name)

	return nil
}

func feedNotFound(name string) error {
	return cerrors.Newf(cerrors.NotFound, "feed not found: %s", name)
}
