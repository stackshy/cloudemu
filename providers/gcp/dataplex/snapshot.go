package dataplex

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Versioned = (*Mock)(nil)

// dataplexSnapshot is the full serialized state of the Dataplex mock. Every
// store holds fully-exported dpdriver value types keyed by their full GCP
// resource name, so each round-trips through the generic memstore helper: no
// field promotion is needed. The operations are records of
// providers/operations. The wired deps (m.opts) and the RWMutex are
// intentionally not serialized.
type dataplexSnapshot struct {
	Lakes  json.RawMessage `json:"lakes,omitempty"`
	Zones  json.RawMessage `json:"zones,omitempty"`
	Assets json.RawMessage `json:"assets,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures every lake, zone and asset as JSON. IncludeBodies is
// unused: Dataplex admin is control-plane only and holds no bulk object
// bodies (the storage/BigQuery resources an asset references live in their
// own services).
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var snap dataplexSnapshot

	dumps := []struct {
		dst *json.RawMessage
		fn  func() ([]byte, error)
	}{
		{&snap.Lakes, m.lakes.Snapshot},
		{&snap.Zones, m.zones.Snapshot},
		{&snap.Assets, m.assets.Snapshot},
	}

	for _, d := range dumps {
		b, err := d.fn()
		if err != nil {
			return nil, fmt.Errorf("dataplex: snapshot store: %w", err)
		}

		*d.dst = b
	}

	return snapshot.Encoded(snap)
}

// Restore rebuilds every lake, zone and asset under its original resource
// name.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap dataplexSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("dataplex: parse snapshot: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	loads := []struct {
		src json.RawMessage
		fn  func([]byte) error
	}{
		{snap.Lakes, m.lakes.LoadSnapshot},
		{snap.Zones, m.zones.LoadSnapshot},
		{snap.Assets, m.assets.LoadSnapshot},
	}

	for _, l := range loads {
		if len(l.src) == 0 {
			continue
		}

		if err := l.fn(l.src); err != nil {
			return fmt.Errorf("dataplex: restore store: %w", err)
		}
	}

	return nil
}
