package cloudasset

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/cloudasset/driver"
)

type cloudAssetSnapshot struct {
	Feeds map[string]driver.Feed `json:"feeds,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures every feed. The export operations are in the snapshot of
// the operation registry. IncludeBodies is unused.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	return snapshot.Encoded(cloudAssetSnapshot{Feeds: m.feeds.All()})
}

// Restore replaces the feeds with the snapshot's.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap cloudAssetSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("cloudasset: parse snapshot: %w", err)
	}

	m.feeds.Clear()

	for name, f := range snap.Feeds {
		m.feeds.Set(name, f)
	}

	return nil
}
