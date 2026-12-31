package dataproc

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Versioned = (*Mock)(nil)

// dataprocSnapshot is the full serialized state of the Dataproc mock. The
// clusters are fully-exported dpdriver values keyed by their full GCP resource
// name (projects/{p}/regions/{r}/clusters/{c}), so they round-trip through the
// generic memstore helper: no field promotion is needed. The operations are
// records of providers/operations. The wired deps (m.opts) and the
// RWMutex are intentionally not serialized.
type dataprocSnapshot struct {
	Clusters json.RawMessage `json:"clusters,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures every cluster as JSON. IncludeBodies is unused:
// Dataproc admin is control-plane only and holds no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var snap dataprocSnapshot

	b, err := m.clusters.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("dataproc: snapshot store: %w", err)
	}

	snap.Clusters = b

	return snapshot.Encoded(snap)
}

// Restore rebuilds every cluster under its original resource name.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap dataprocSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("dataproc: parse snapshot: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if len(snap.Clusters) == 0 {
		return nil
	}

	if err := m.clusters.LoadSnapshot(snap.Clusters); err != nil {
		return fmt.Errorf("dataproc: restore store: %w", err)
	}

	return nil
}
