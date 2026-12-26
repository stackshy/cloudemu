package resourceexplorer2

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/resourceexplorer2/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

type rxSnapshot struct {
	Views       map[string]*driver.View  `json:"views,omitempty"`
	Indexes     map[string]*driver.Index `json:"indexes"` // kept when empty, so a deleted index stays deleted
	DefaultView string                   `json:"defaultView,omitempty"`
}

// Snapshot captures the views, indexes and default view. IncludeBodies is
// unused: there are no bulk bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return snapshot.Encoded(rxSnapshot{Views: m.views, Indexes: m.indexes, DefaultView: m.defaultView})
}

// Restore replaces the state with a snapshot. A snapshot without indexes, from
// before this state was saved, leaves the region with a fresh LOCAL index, as
// New does.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap rxSnapshot
	if len(seg.State) > 0 {
		if err := json.Unmarshal(seg.State, &snap); err != nil {
			return fmt.Errorf("resourceexplorer2: restore: %w", err)
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	m.reset()

	if snap.Indexes != nil {
		m.indexes = snap.Indexes
	}

	if snap.Views != nil {
		m.views = snap.Views
	}

	m.defaultView = snap.DefaultView

	return nil
}
