package predefinedtags

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Versioned = (*Mock)(nil)

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures every predefined tag name with its values. IncludeBodies is unused.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	data, err := m.store.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("predefinedtags: snapshot store: %w", err)
	}

	return snapshot.Encoded(json.RawMessage(data))
}

// Restore rebuilds every predefined tag name.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	if len(seg.State) == 0 {
		return nil
	}

	if err := m.store.LoadSnapshot(seg.State); err != nil {
		return fmt.Errorf("predefinedtags: restore store: %w", err)
	}

	return nil
}
