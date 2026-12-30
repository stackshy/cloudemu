package serviceusage

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

// serviceUsageSnapshot holds, by project id and service name, whether a
// service is enabled, for the services that are not in their default state.
type serviceUsageSnapshot struct {
	States map[string]map[string]bool `json:"states,omitempty"`
}

// Snapshot captures the state of every project. IncludeBodies is unused.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return snapshot.Encoded(serviceUsageSnapshot{States: m.states})
}

// Restore replaces the state with the snapshot's.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap serviceUsageSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("serviceusage: parse snapshot: %w", err)
	}

	if snap.States == nil {
		snap.States = map[string]map[string]bool{}
	}

	m.mu.Lock()
	m.states = snap.States
	m.mu.Unlock()

	return nil
}
