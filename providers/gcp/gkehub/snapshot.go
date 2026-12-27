package gkehub

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Versioned = (*Mock)(nil)

// gkehubSnapshot is the full serialized state of the GKE Hub mock. All three
// stores hold fully-exported gdriver value types keyed by their full GCP
// resource name, so each round-trips through the generic memstore helper: no
// field promotion is needed. The operations are records of
// providers/operations. The wired deps (m.opts) and the RWMutex are
// intentionally not serialized.
type gkehubSnapshot struct {
	Memberships json.RawMessage `json:"memberships,omitempty"`
	Features    json.RawMessage `json:"features,omitempty"`
	Fleets      json.RawMessage `json:"fleets,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures every membership, feature and fleet as JSON. IncludeBodies
// is unused: GKE Hub admin is control-plane only and holds no bulk object
// bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var snap gkehubSnapshot

	dumps := []struct {
		dst *json.RawMessage
		fn  func() ([]byte, error)
	}{
		{&snap.Memberships, m.memberships.Snapshot},
		{&snap.Features, m.features.Snapshot},
		{&snap.Fleets, m.fleets.Snapshot},
	}

	for _, d := range dumps {
		b, err := d.fn()
		if err != nil {
			return nil, fmt.Errorf("gkehub: snapshot store: %w", err)
		}

		*d.dst = b
	}

	return snapshot.Encoded(snap)
}

// Restore rebuilds every membership, feature and fleet under its original
// resource name.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap gkehubSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("gkehub: parse snapshot: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	loads := []struct {
		src json.RawMessage
		fn  func([]byte) error
	}{
		{snap.Memberships, m.memberships.LoadSnapshot},
		{snap.Features, m.features.LoadSnapshot},
		{snap.Fleets, m.fleets.LoadSnapshot},
	}

	for _, l := range loads {
		if len(l.src) == 0 {
			continue
		}

		if err := l.fn(l.src); err != nil {
			return fmt.Errorf("gkehub: restore store: %w", err)
		}
	}

	return nil
}
