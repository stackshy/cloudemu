package datastream

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Versioned = (*Mock)(nil)

// datastreamSnapshot is the full serialized state of the Datastream mock.
// Both stores hold fully-exported dsdriver value types keyed by their full
// GCP resource name, so each round-trips through the generic memstore
// helper: no field promotion is needed. The operations are records of
// providers/operations. The wired deps (m.opts) and the RWMutex are
// intentionally not serialized.
type datastreamSnapshot struct {
	Profiles json.RawMessage `json:"profiles,omitempty"`
	Streams  json.RawMessage `json:"streams,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures every connection profile and stream as JSON.
// IncludeBodies is unused: Datastream admin is control-plane only and holds
// no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var snap datastreamSnapshot

	dumps := []struct {
		dst *json.RawMessage
		fn  func() ([]byte, error)
	}{
		{&snap.Profiles, m.profiles.Snapshot},
		{&snap.Streams, m.streams.Snapshot},
	}

	for _, d := range dumps {
		b, err := d.fn()
		if err != nil {
			return nil, fmt.Errorf("datastream: snapshot store: %w", err)
		}

		*d.dst = b
	}

	return snapshot.Encoded(snap)
}

// Restore rebuilds every connection profile and stream under its original
// resource name.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap datastreamSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("datastream: parse snapshot: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	loads := []struct {
		src json.RawMessage
		fn  func([]byte) error
	}{
		{snap.Profiles, m.profiles.LoadSnapshot},
		{snap.Streams, m.streams.LoadSnapshot},
	}

	for _, l := range loads {
		if len(l.src) == 0 {
			continue
		}

		if err := l.fn(l.src); err != nil {
			return fmt.Errorf("datastream: restore store: %w", err)
		}
	}

	return nil
}
