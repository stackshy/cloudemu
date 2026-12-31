package grafana

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/grafana/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// grafanaSnapshot is the full serialized state of the Grafana mock, keyed by
// workspace id. API key and token secrets are not in it because the mock never
// keeps them. Transitional statuses are not saved: a restored workspace has
// settled, and one that was being deleted is gone. Access is created on first
// use, so a workspace may have none.
type grafanaSnapshot struct {
	Workspaces map[string]driver.Workspace `json:"workspaces,omitempty"`
	Access     map[string]*workspaceAccess `json:"access,omitempty"`
}

// Snapshot captures the mock's entire state as JSON. IncludeBodies is unused. Grafana is
// control-plane only and holds no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	snap := grafanaSnapshot{Workspaces: m.workspaces.All(), Access: map[string]*workspaceAccess{}}

	for id := range snap.Workspaces {
		if m.deleting[id] {
			delete(snap.Workspaces, id)
		} else if a, ok := m.access[id]; ok {
			snap.Access[id] = a
		}
	}

	b, err := snapshot.Encoded(snap)
	if err != nil {
		return nil, fmt.Errorf("grafana: snapshot: %w", err)
	}

	return b, nil
}

// Restore rebuilds the mock's state under the original identities: every
// workspace id (and the arn and endpoint derived from it) is preserved, so a
// restore is transparent to clients.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap grafanaSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("grafana: parse snapshot: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	for id := range snap.Workspaces {
		m.remove(id)
		m.workspaces.Set(id, snap.Workspaces[id])

		if a := snap.Access[id]; a != nil {
			m.access[id] = a.init()
		}
	}

	return nil
}
