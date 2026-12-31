package datafactory

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

// Compile-time check that Mock is persistable.
var _ snapshot.Versioned = (*Mock)(nil)

// dfSnapshot is the full serialized state of the Data Factory mock. The store
// holds fully-exported driver value types (identity, generic-JSON maps included)
// and round-trips through the generic memstore helper; the *config.Options is
// intentionally not captured.
type dfSnapshot struct {
	Factories json.RawMessage `json:"factories,omitempty"`
	ETagSeq   uint64          `json:"etagSeq,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures the mock's entire state as JSON. IncludeBodies is unused:
// the factory mock holds no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.Lock()
	seq := m.etagSeq.Load()
	f, err := m.factories.Snapshot()
	m.mu.Unlock()

	if err != nil {
		return nil, fmt.Errorf("azure data factory: snapshot factories: %w", err)
	}

	return snapshot.Encoded(dfSnapshot{Factories: f, ETagSeq: seq})
}

// Restore rebuilds the mock's state under the original identities: every
// resource-group/name key round-trips unchanged. Legacy snapshots without an
// ETag are backfilled so conditional writes remain enforceable.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap dfSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("azure data factory: parse snapshot: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if len(snap.Factories) > 0 {
		if err := m.factories.LoadSnapshot(snap.Factories); err != nil {
			return fmt.Errorf("azure data factory: restore factories: %w", err)
		}

		for _, k := range m.factories.Keys() {
			if f, ok := m.factories.Get(k); ok && f.ETag == "" {
				f.ETag = nextFactoryETag(k, f.CreateTime, "", 0)
				m.factories.Set(k, f)
			}
		}
	}

	_ = m.etagSeq.Mutate(func(v *uint64) error {
		*v = snap.ETagSeq

		return nil
	})

	return nil
}
