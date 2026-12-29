package spanner

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Versioned = (*Mock)(nil)

// spannerSnapshot is the full serialized state of the Spanner admin mock. Every
// store holds a fully-exported spdriver value type keyed by its full GCP resource
// name (projects/{p}/instances/{i}[/databases/{d}]), so each round-trips through
// the generic memstore helper: no field promotion is needed. The operations
// are records of providers/operations. The wired deps (m.opts) and the RWMutex are
// intentionally not serialized.
type spannerSnapshot struct {
	Instances json.RawMessage `json:"instances,omitempty"`
	Databases json.RawMessage `json:"databases,omitempty"`
	Backups   json.RawMessage `json:"backups,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures every instance, database and backup as JSON.
// IncludeBodies is unused: Spanner admin is control-plane only and holds no bulk
// object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var snap spannerSnapshot

	dumps := []struct {
		dst *json.RawMessage
		fn  func() ([]byte, error)
	}{
		{&snap.Instances, m.instances.Snapshot},
		{&snap.Databases, m.databases.Snapshot},
		{&snap.Backups, m.backups.Snapshot},
	}

	for _, d := range dumps {
		b, err := d.fn()
		if err != nil {
			return nil, fmt.Errorf("spanner: snapshot store: %w", err)
		}

		*d.dst = b
	}

	return snapshot.Encoded(snap)
}

// Restore rebuilds every instance and database under its original resource name,
// so database->instance cross-references survive a restore.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap spannerSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("spanner: parse snapshot: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	loads := []struct {
		src json.RawMessage
		fn  func([]byte) error
	}{
		{snap.Instances, m.instances.LoadSnapshot},
		{snap.Databases, m.databases.LoadSnapshot},
		{snap.Backups, m.backups.LoadSnapshot},
	}

	for _, l := range loads {
		if len(l.src) == 0 {
			continue
		}

		if err := l.fn(l.src); err != nil {
			return fmt.Errorf("spanner: restore store: %w", err)
		}
	}

	return nil
}
