package dataform

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Versioned = (*Mock)(nil)

// dataformSnapshot is the full serialized state of the Dataform mock. The store
// holds fully-exported driver value types keyed by their full GCP resource name,
// so it round-trips through the generic memstore helper: no field promotion is
// needed. The wired deps (m.opts) and the RWMutex are intentionally not
// serialized.
type dataformSnapshot struct {
	Repositories json.RawMessage `json:"repositories,omitempty"`
	Configs      json.RawMessage `json:"configs,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures every repository as JSON. IncludeBodies is unused: Dataform
// is control-plane only and holds no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	b, err := m.repositories.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("dataform: snapshot store: %w", err)
	}

	configs, err := m.configs.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("dataform: snapshot configs: %w", err)
	}

	return snapshot.Encoded(dataformSnapshot{Repositories: b, Configs: configs})
}

// Restore rebuilds every repository and config under its original name.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap dataformSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("dataform: parse snapshot: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if len(snap.Repositories) > 0 {
		if err := m.repositories.LoadSnapshot(snap.Repositories); err != nil {
			return fmt.Errorf("dataform: restore store: %w", err)
		}
	}

	if len(snap.Configs) > 0 {
		if err := m.configs.LoadSnapshot(snap.Configs); err != nil {
			return fmt.Errorf("dataform: restore configs: %w", err)
		}
	}

	return nil
}
