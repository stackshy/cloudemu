package filestore

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/filestore/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// filestoreSnapshot is the saved state: every instance and the address
// counter, so a restored backend hands out the same next address.
type filestoreSnapshot struct {
	Instances map[string]*driver.Instance `json:"instances,omitempty"`
	NextIP    uint32                      `json:"nextIP,omitempty"`
}

// Snapshot captures every instance. IncludeBodies is unused.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	snap := filestoreSnapshot{Instances: make(map[string]*driver.Instance, len(m.instances)), NextIP: m.nextIP}

	for name, inst := range m.instances {
		out := inst.Clone()
		snap.Instances[name] = &out
	}

	return snapshot.Encoded(snap)
}

// Restore replaces the state with the snapshot.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap filestoreSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("filestore: parse snapshot: %w", err)
	}

	instances := make(map[string]*driver.Instance, len(snap.Instances))

	for name, inst := range snap.Instances {
		if inst != nil {
			instances[name] = inst
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	m.instances = instances
	m.nextIP = snap.NextIP

	return nil
}
