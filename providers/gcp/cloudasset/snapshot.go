package cloudasset

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

type cloudAssetSnapshot struct {
	Feeds map[string]*Feed `json:"feeds,omitempty"`
}

// Snapshot captures every feed. IncludeBodies is unused.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	snap := cloudAssetSnapshot{Feeds: make(map[string]*Feed, len(m.feeds))}
	for name, f := range m.feeds {
		snap.Feeds[name] = f.clone()
	}

	return snapshot.Encoded(snap)
}

// Restore replaces the feeds with the snapshot's.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap cloudAssetSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("cloudasset: parse snapshot: %w", err)
	}

	feeds := make(map[string]*Feed, len(snap.Feeds))

	for name, f := range snap.Feeds {
		if f != nil {
			feeds[name] = f.clone()
		}
	}

	m.mu.Lock()
	m.feeds = feeds
	m.mu.Unlock()

	return nil
}
