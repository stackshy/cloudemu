package operations

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// registrySnapshot is the saved state: the records in creation order, and the
// last sequence number handed out, which may belong to a deleted record.
type registrySnapshot struct {
	Operations []opdriver.Operation `json:"operations,omitempty"`
	Seq        uint64               `json:"seq,omitempty"`
}

// Snapshot captures every record.
func (m *Mock) Snapshot(context.Context, snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	snap := registrySnapshot{Operations: m.under(func(string) bool { return true }), Seq: m.seq}
	m.mu.RUnlock()

	return snapshot.Encoded(snap)
}

// Restore loads the records in their saved order. A registry with lower caps
// than the saved one keeps the newest records.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap registrySnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("operations: parse snapshot: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	m.records.Clear()
	clear(m.parents)

	for i := range snap.Operations {
		m.add(snap.Operations[i])
	}

	m.seq = snap.Seq

	return nil
}
