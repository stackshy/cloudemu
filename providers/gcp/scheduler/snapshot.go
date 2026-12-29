package scheduler

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Versioned = (*Mock)(nil)

// schedulerSnapshot is the full serialized state of the Cloud Scheduler mock.
// The jobs store holds fully-exported driver.Job value types keyed by resource
// name, so it round-trips through the generic memstore helper unchanged; the
// mutex and wired options are intentionally not serialized.
type schedulerSnapshot struct {
	Jobs json.RawMessage `json:"jobs,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures every job as JSON. IncludeBodies is unused: Cloud
// Scheduler holds no object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	jobs, err := m.jobs.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("scheduler: snapshot jobs: %w", err)
	}

	return snapshot.Encoded(schedulerSnapshot{Jobs: jobs})
}

// Restore rebuilds every job under its original resource name.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap schedulerSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("scheduler: parse snapshot: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if len(snap.Jobs) == 0 {
		return nil
	}

	if err := m.jobs.LoadSnapshot(snap.Jobs); err != nil {
		return fmt.Errorf("scheduler: restore jobs: %w", err)
	}

	return nil
}
