package filestore

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// filestoreSnapshot is the saved state: every instance and the address
// counter, so a restored backend hands out the same next address.
type filestoreSnapshot struct {
	Instances map[string]*Instance `json:"instances,omitempty"`
	NextIP    uint32               `json:"nextIP,omitempty"`
}

// Snapshot captures every instance. IncludeBodies is unused.
func (s *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	snap := filestoreSnapshot{Instances: make(map[string]*Instance, len(s.instances)), NextIP: s.nextIP}
	for name, m := range s.instances {
		snap.Instances[name] = m.clone()
	}

	return snapshot.Encoded(snap)
}

// Restore replaces the state with the snapshot.
func (s *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap filestoreSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("filestore: parse snapshot: %w", err)
	}

	instances := make(map[string]*Instance, len(snap.Instances))

	for name, m := range snap.Instances {
		if m != nil {
			instances[name] = m.clone()
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.instances = instances
	s.nextIP = snap.NextIP

	return nil
}
