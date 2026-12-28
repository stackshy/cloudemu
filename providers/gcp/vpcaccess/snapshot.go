package vpcaccess

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Versioned = (*Mock)(nil)

// vpcaccessSnapshot is the full serialized state of the Serverless VPC Access
// mock. Every store holds fully-exported vpcdriver value types keyed by their
// full GCP resource name, so each round-trips through the generic memstore
// helper: no field promotion is needed. The operations are records of
// providers/operations. The wired deps (m.opts) and the RWMutex are
// intentionally not serialized.
type vpcaccessSnapshot struct {
	Connectors json.RawMessage `json:"connectors,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures every connector as JSON. IncludeBodies is unused:
// Serverless VPC Access admin is control-plane only and holds no bulk object
// bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var snap vpcaccessSnapshot

	dumps := []struct {
		dst *json.RawMessage
		fn  func() ([]byte, error)
	}{
		{&snap.Connectors, m.connectors.Snapshot},
	}

	for _, d := range dumps {
		b, err := d.fn()
		if err != nil {
			return nil, fmt.Errorf("vpcaccess: snapshot store: %w", err)
		}

		*d.dst = b
	}

	return snapshot.Encoded(snap)
}

// Restore rebuilds every connector under its original resource name.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap vpcaccessSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("vpcaccess: parse snapshot: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	loads := []struct {
		src json.RawMessage
		fn  func([]byte) error
	}{
		{snap.Connectors, m.connectors.LoadSnapshot},
	}

	for _, l := range loads {
		if len(l.src) == 0 {
			continue
		}

		if err := l.fn(l.src); err != nil {
			return fmt.Errorf("vpcaccess: restore store: %w", err)
		}
	}

	return nil
}
