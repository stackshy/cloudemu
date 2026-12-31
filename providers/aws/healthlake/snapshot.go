package healthlake

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/healthlake/driver"
)

var _ snapshot.Versioned = (*Mock)(nil)

// healthlakeSnapshot is the full serialized state of the HealthLake mock. The
// store holds exported driver types, so it serializes directly, keyed by
// data-store id. The wired opts are not serialized.
type healthlakeSnapshot struct {
	Datastores map[string]driver.Datastore `json:"datastores,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures the mock's entire state as JSON. IncludeBodies is unused. HealthLake is
// control-plane only and holds no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	snap := healthlakeSnapshot{}

	if m.datastores.Len() > 0 {
		snap.Datastores = m.datastores.All()
	}

	b, err := snapshot.Encoded(snap)
	if err != nil {
		return nil, fmt.Errorf("healthlake: snapshot: %w", err)
	}

	return b, nil
}

// Restore rebuilds the mock's state under the original identities: every
// data-store id (and the arn and endpoint derived from it) is preserved, so a
// restore is transparent to clients.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap healthlakeSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("healthlake: parse snapshot: %w", err)
	}

	for id := range snap.Datastores {
		m.datastores.Set(id, snap.Datastores[id])
	}

	return nil
}
