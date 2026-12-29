package servicequotas

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/servicequotas/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

type sqSnapshot struct {
	Quotas   map[string]driver.Quota `json:"quotas,omitempty"`
	Requests []driver.ChangeRequest  `json:"requests,omitempty"`
}

// Snapshot captures the quotas set over the built-in ones and every request.
// The built-in quotas are not state.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return snapshot.Encoded(sqSnapshot{Quotas: m.custom, Requests: m.requests})
}

// Restore replaces the set quotas and the requests with a snapshot.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap sqSnapshot
	if len(seg.State) > 0 {
		if err := json.Unmarshal(seg.State, &snap); err != nil {
			return fmt.Errorf("servicequotas: restore: %w", err)
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	m.custom = map[string]driver.Quota{}
	maps.Copy(m.custom, snap.Quotas)
	m.requests = slices.Clone(snap.Requests)

	return nil
}
