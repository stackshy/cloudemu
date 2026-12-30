package securesourcemanager

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Versioned = (*Mock)(nil)

// securesourcemanagerSnapshot is the full serialized state of the Secure
// Source Manager mock. Every store holds fully-exported ssmdriver value types
// keyed by their full GCP resource name, so each round-trips through the
// generic memstore helper: no field promotion is needed. The operations are
// records of providers/operations. The wired deps (m.opts) and the RWMutex are
// intentionally not serialized.
type securesourcemanagerSnapshot struct {
	Instances    json.RawMessage `json:"instances,omitempty"`
	Repositories json.RawMessage `json:"repositories,omitempty"`
	BranchRules  json.RawMessage `json:"branchRules,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures every instance and repository as JSON. IncludeBodies is
// unused: Secure Source Manager admin is control-plane only and holds no bulk
// object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var snap securesourcemanagerSnapshot

	dumps := []struct {
		dst *json.RawMessage
		fn  func() ([]byte, error)
	}{
		{&snap.Instances, m.instances.Snapshot},
		{&snap.Repositories, m.repositories.Snapshot},
		{&snap.BranchRules, m.branchRules.Snapshot},
	}

	for _, d := range dumps {
		b, err := d.fn()
		if err != nil {
			return nil, fmt.Errorf("securesourcemanager: snapshot store: %w", err)
		}

		*d.dst = b
	}

	return snapshot.Encoded(snap)
}

// Restore rebuilds every instance and repository under its original resource
// name.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap securesourcemanagerSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("securesourcemanager: parse snapshot: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	loads := []struct {
		src json.RawMessage
		fn  func([]byte) error
	}{
		{snap.Instances, m.instances.LoadSnapshot},
		{snap.Repositories, m.repositories.LoadSnapshot},
		{snap.BranchRules, m.branchRules.LoadSnapshot},
	}

	for _, l := range loads {
		if len(l.src) == 0 {
			continue
		}

		if err := l.fn(l.src); err != nil {
			return fmt.Errorf("securesourcemanager: restore store: %w", err)
		}
	}

	return nil
}
