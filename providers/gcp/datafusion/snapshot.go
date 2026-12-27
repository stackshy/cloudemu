package datafusion

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Versioned = (*Mock)(nil)

// datafusionSnapshot is the full serialized state of the Data Fusion mock.
// Every store holds fully-exported dfdriver value types keyed by their full
// GCP resource name, so each round-trips through the generic memstore
// helper: no field promotion is needed. The operations are records of
// providers/operations. The wired deps (m.opts) and the RWMutex are
// intentionally not serialized.
type datafusionSnapshot struct {
	Instances json.RawMessage `json:"instances,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures every instance as JSON. IncludeBodies is unused: Data
// Fusion admin is control-plane only and holds no bulk bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var snap datafusionSnapshot

	dumps := []struct {
		dst *json.RawMessage
		fn  func() ([]byte, error)
	}{
		{&snap.Instances, m.instances.Snapshot},
	}

	for _, d := range dumps {
		b, err := d.fn()
		if err != nil {
			return nil, fmt.Errorf("datafusion: snapshot store: %w", err)
		}

		*d.dst = b
	}

	return snapshot.Encoded(snap)
}

// Restore rebuilds every instance under its original resource name.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap datafusionSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("datafusion: parse snapshot: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	loads := []struct {
		src json.RawMessage
		fn  func([]byte) error
	}{
		{snap.Instances, m.instances.LoadSnapshot},
	}

	for _, l := range loads {
		if len(l.src) == 0 {
			continue
		}

		if err := l.fn(l.src); err != nil {
			return fmt.Errorf("datafusion: restore store: %w", err)
		}
	}

	return nil
}
