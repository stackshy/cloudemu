package resourceexplorer2

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

type registrySnapshot struct {
	Regions map[string]*regionState `json:"regions,omitempty"`
	Tasks   map[string]*setupTask   `json:"tasks,omitempty"`
}

// Snapshot captures the whole account's state, every Region included, so it is
// taken once per account rather than once per Region.
func (m *Mock) Snapshot(_ context.Context, _ bool) (json.RawMessage, error) {
	m.reg.mu.RLock()
	defer m.reg.mu.RUnlock()

	b, err := json.Marshal(registrySnapshot{Regions: m.reg.regions, Tasks: m.reg.tasks})
	if err != nil {
		return nil, fmt.Errorf("resourceexplorer2: snapshot: %w", err)
	}

	return b, nil
}

// Restore replaces the account's state. A live Region the snapshot does not
// mention keeps an implicit index.
func (m *Mock) Restore(_ context.Context, data json.RawMessage) error {
	var snap registrySnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return fmt.Errorf("resourceexplorer2: parse snapshot: %w", err)
	}

	m.reg.mu.Lock()
	defer m.reg.mu.Unlock()

	m.reg.regions = map[string]*regionState{}
	m.reg.tasks = map[string]*setupTask{}

	for name, st := range snap.Regions {
		if st == nil {
			continue
		}

		if st.Views == nil {
			st.Views = map[string]*viewRecord{}
		}

		m.reg.regions[name] = st
	}

	for id, task := range snap.Tasks {
		if task != nil {
			m.reg.tasks[id] = task
		}
	}

	for _, live := range m.reg.attached {
		live.ensureImplicitIndex()
	}

	return nil
}
