package cloudtasks

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// cloudtasksSnapshot is the full serialized state of the Cloud Tasks mock. The
// queues and tasks stores hold fully-exported value types keyed by resource
// name (including any stored IAM policy), so they round-trip through the
// generic memstore helper unchanged; the deleted-name tombstones are plain
// maps. The mutex and wired options are intentionally not serialized. Tasks and
// tombstones are omitempty so older snapshots restore unchanged.
type cloudtasksSnapshot struct {
	Queues     json.RawMessage      `json:"queues,omitempty"`
	Tasks      json.RawMessage      `json:"tasks,omitempty"`
	QueueTombs map[string]time.Time `json:"queueTombs,omitempty"`
	TaskTombs  map[string]time.Time `json:"taskTombs,omitempty"`
}

// Snapshot captures every queue and task as JSON. includeAssets is unused:
// Cloud Tasks holds no object bodies.
func (m *Mock) Snapshot(_ context.Context, _ bool) (json.RawMessage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	queues, err := m.queues.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("cloudtasks: snapshot queues: %w", err)
	}

	tasks, err := m.tasks.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("cloudtasks: snapshot tasks: %w", err)
	}

	return json.Marshal(cloudtasksSnapshot{
		Queues:     queues,
		Tasks:      tasks,
		QueueTombs: m.queueTombs,
		TaskTombs:  m.taskTombs,
	})
}

// Restore rebuilds every queue and task under its original resource name.
func (m *Mock) Restore(_ context.Context, data json.RawMessage) error {
	var snap cloudtasksSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return fmt.Errorf("cloudtasks: parse snapshot: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if len(snap.Queues) == 0 {
		return nil
	}

	if err := m.queues.LoadSnapshot(snap.Queues); err != nil {
		return fmt.Errorf("cloudtasks: restore queues: %w", err)
	}

	m.tasks.Clear()

	if len(snap.Tasks) > 0 {
		if err := m.tasks.LoadSnapshot(snap.Tasks); err != nil {
			return fmt.Errorf("cloudtasks: restore tasks: %w", err)
		}
	}

	m.queueTombs = nonNilTombs(snap.QueueTombs)
	m.taskTombs = nonNilTombs(snap.TaskTombs)

	return nil
}

func nonNilTombs(in map[string]time.Time) map[string]time.Time {
	if in == nil {
		return map[string]time.Time{}
	}

	return in
}
