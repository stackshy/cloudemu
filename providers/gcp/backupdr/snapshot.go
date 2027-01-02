package backupdr

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Versioned = (*Mock)(nil)

// backupdrSnapshot is the full serialized state of the Backup and DR mock.
// Every store holds fully-exported bdrdriver value types keyed by their full
// GCP resource name, so each round-trips through the generic memstore
// helper: no field promotion is needed. The operations are records of
// providers/operations. The wired deps (m.opts) and the RWMutex are
// intentionally not serialized.
type backupdrSnapshot struct {
	Vaults    json.RawMessage `json:"backupVaults,omitempty"`
	Completed json.RawMessage `json:"completedRequests,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures every backup vault as JSON. IncludeBodies is unused:
// Backup and DR admin is control-plane only and holds no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var snap backupdrSnapshot

	dumps := []struct {
		dst *json.RawMessage
		fn  func() ([]byte, error)
	}{
		{&snap.Vaults, m.vaults.Snapshot},
		{&snap.Completed, m.completed.Snapshot},
	}

	for _, d := range dumps {
		b, err := d.fn()
		if err != nil {
			return nil, fmt.Errorf("backupdr: snapshot store: %w", err)
		}

		*d.dst = b
	}

	return snapshot.Encoded(snap)
}

// Restore rebuilds every backup vault under its original resource name.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap backupdrSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("backupdr: parse snapshot: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	loads := []struct {
		src json.RawMessage
		fn  func([]byte) error
	}{
		{snap.Vaults, m.vaults.LoadSnapshot},
		{snap.Completed, m.completed.LoadSnapshot},
	}

	for _, l := range loads {
		if len(l.src) == 0 {
			continue
		}

		if err := l.fn(l.src); err != nil {
			return fmt.Errorf("backupdr: restore store: %w", err)
		}
	}

	return nil
}
