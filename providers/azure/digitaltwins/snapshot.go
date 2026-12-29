package digitaltwins

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Versioned = (*Mock)(nil)

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures every Digital Twins instance keyed by its (lowercased)
// resource id. The estate tenant id is deterministic (minted from a fixed seed
// in New), so it needs no persistence. IncludeBodies is unused: instances hold
// no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	data, err := m.store.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("digitaltwins: snapshot store: %w", err)
	}

	return snapshot.Encoded(json.RawMessage(data))
}

// Restore rebuilds every Digital Twins instance under its original id.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if len(seg.State) == 0 {
		return nil
	}

	if err := m.store.LoadSnapshot(seg.State); err != nil {
		return fmt.Errorf("digitaltwins: restore store: %w", err)
	}

	return nil
}
