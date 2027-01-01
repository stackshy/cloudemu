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
	Factories            json.RawMessage `json:"factories,omitempty"`
	LinkedServices       json.RawMessage `json:"linkedServices,omitempty"`
	LinkedServiceETagSeq uint64          `json:"linkedServiceETagSeq,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures the mock's entire state as JSON. IncludeBodies is unused:
// the factory mock holds no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.lsMu.Lock()
	defer m.lsMu.Unlock()

	f, err := m.factories.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("azure data factory: snapshot factories: %w", err)
	}

	ls, err := m.linkedServices.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("azure data factory: snapshot linked services: %w", err)
	}

	return snapshot.Encoded(dfSnapshot{
		Factories:            f,
		LinkedServices:       ls,
		LinkedServiceETagSeq: m.linkedServiceETagSeq.Load(),
	})
}

// Restore rebuilds the mock's state under the original identities: every
// resource-group/name key round-trips unchanged.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap dfSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("azure data factory: parse snapshot: %w", err)
	}

	m.lsMu.Lock()
	defer m.lsMu.Unlock()

	if len(snap.Factories) > 0 {
		if err := m.factories.LoadSnapshot(snap.Factories); err != nil {
			return fmt.Errorf("azure data factory: restore factories: %w", err)
		}
	}

	if len(snap.LinkedServices) > 0 {
		if err := m.linkedServices.LoadSnapshot(snap.LinkedServices); err != nil {
			return fmt.Errorf("azure data factory: restore linked services: %w", err)
		}
	} else {
		for _, k := range m.linkedServices.Keys() {
			m.linkedServices.Delete(k)
		}
	}

	_ = m.linkedServiceETagSeq.Mutate(func(v *uint64) error {
		*v = snap.LinkedServiceETagSeq

		return nil
	})

	return nil
}
