package tagsatscope

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Versioned = (*Mock)(nil)

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures every tag set keyed by its scope. IncludeBodies is unused.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	data, err := m.store.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("tagsatscope: snapshot store: %w", err)
	}

	return snapshot.Encoded(json.RawMessage(data))
}

// Restore rebuilds every tag set under its original scope.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	if len(seg.State) == 0 {
		return nil
	}

	if err := m.store.LoadSnapshot(seg.State); err != nil {
		return fmt.Errorf("tagsatscope: restore store: %w", err)
	}

	return nil
}
