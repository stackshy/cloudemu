package streamanalytics

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Versioned = (*Mock)(nil)

// snapshotState is the on-disk shape: both the job and child stores keyed by
// their (lowercased) resource ids.
type snapshotState struct {
	Jobs     json.RawMessage `json:"jobs,omitempty"`
	Children json.RawMessage `json:"children,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures every streaming job and its child resources. IncludeBodies
// is unused: these resources hold no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	jobs, err := m.jobs.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("streamanalytics: snapshot jobs: %w", err)
	}

	children, err := m.children.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("streamanalytics: snapshot children: %w", err)
	}

	data, err := snapshot.Encoded(snapshotState{Jobs: jobs, Children: children})
	if err != nil {
		return nil, fmt.Errorf("streamanalytics: marshal snapshot: %w", err)
	}

	return data, nil
}

// Restore rebuilds every streaming job and child resource under its original id.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if len(seg.State) == 0 {
		return nil
	}

	var state snapshotState
	if err := json.Unmarshal(seg.State, &state); err != nil {
		return fmt.Errorf("streamanalytics: unmarshal snapshot: %w", err)
	}

	if len(state.Jobs) > 0 {
		if err := m.jobs.LoadSnapshot(state.Jobs); err != nil {
			return fmt.Errorf("streamanalytics: restore jobs: %w", err)
		}
	}

	if len(state.Children) > 0 {
		if err := m.children.LoadSnapshot(state.Children); err != nil {
			return fmt.Errorf("streamanalytics: restore children: %w", err)
		}
	}

	return nil
}
