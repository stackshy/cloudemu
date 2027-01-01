package resourceexplorer2

import (
	"context"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// rxSnapshot is what one region saves: its own state, that of the regions its
// setup tasks touched and that have no mock to save them, and the tasks.
type rxSnapshot struct {
	Views       map[string]*viewRecord  `json:"views,omitempty"`
	Indexes     map[string]*indexRecord `json:"indexes"` // kept when empty, so a deleted index stays deleted
	DefaultView string                  `json:"defaultView,omitempty"`

	SetUpRegions map[string]*regionState `json:"setUpRegions,omitempty"`
	Tasks        map[string]*setupTask   `json:"tasks,omitempty"`
}

// Snapshot captures the state the region saves. There are no bulk bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.reg.mu.RLock()
	defer m.reg.mu.RUnlock()

	st := m.state()
	snap := rxSnapshot{
		Views: st.Views, Indexes: map[string]*indexRecord{}, DefaultView: st.DefaultView,
		SetUpRegions: map[string]*regionState{}, Tasks: map[string]*setupTask{},
	}

	if st.Index != nil {
		snap.Indexes[m.region] = st.Index
	}

	for name, other := range m.reg.regions {
		if m.reg.attached[name] == nil && other.savedBy == m.region {
			snap.SetUpRegions[name] = other
		}
	}

	for id, task := range m.reg.tasks {
		if task.savedBy == m.region {
			snap.Tasks[id] = task
		}
	}

	return snapshot.Encoded(snap)
}

// Restore replaces what the region saves with a snapshot. An empty one leaves
// the region with a fresh LOCAL index, as New does.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap rxSnapshot
	if len(seg.State) > 0 {
		if err := seg.Decode(&snap); err != nil {
			return fmt.Errorf("resourceexplorer2: restore: %w", err)
		}
	}

	m.reg.mu.Lock()
	defer m.reg.mu.Unlock()

	m.forget()

	if snap.Indexes == nil {
		m.ensureIndex()

		return nil
	}

	st := m.touch(m.region)
	st.Index = snap.Indexes[m.region]
	st.DefaultView = snap.DefaultView

	if snap.Views != nil {
		st.Views = snap.Views
	}

	for name, other := range snap.SetUpRegions {
		if other == nil {
			continue
		}

		if other.Views == nil {
			other.Views = map[string]*viewRecord{}
		}

		other.savedBy = m.region
		m.reg.regions[name] = other
	}

	for id, task := range snap.Tasks {
		if task != nil {
			task.savedBy = m.region
			m.reg.tasks[id] = task
		}
	}

	return nil
}

// forget drops everything the region saves. The caller holds the write lock.
func (m *Mock) forget() {
	delete(m.reg.regions, m.region)

	for name, st := range m.reg.regions {
		if m.reg.attached[name] == nil && st.savedBy == m.region {
			delete(m.reg.regions, name)
		}
	}

	for id, task := range m.reg.tasks {
		if task.savedBy == m.region {
			delete(m.reg.tasks, id)
		}
	}
}
