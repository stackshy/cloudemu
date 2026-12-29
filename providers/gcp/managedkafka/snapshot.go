package managedkafka

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Versioned = (*Mock)(nil)

// managedkafkaSnapshot is the full serialized state of the Managed Kafka mock.
// Every store holds fully-exported mkdriver value types keyed by their full
// GCP resource name, so each round-trips through the generic memstore helper.
// The operations are records of providers/operations. The wired deps (m.opts)
// and the RWMutex are intentionally not serialized.
type managedkafkaSnapshot struct {
	Clusters json.RawMessage `json:"clusters,omitempty"`
	Topics   json.RawMessage `json:"topics,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures every cluster and topic as JSON. IncludeBodies is unused:
// Managed Kafka is control-plane only and holds no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var snap managedkafkaSnapshot

	dumps := []struct {
		dst *json.RawMessage
		fn  func() ([]byte, error)
	}{
		{&snap.Clusters, m.clusters.Snapshot},
		{&snap.Topics, m.topics.Snapshot},
	}

	for _, d := range dumps {
		b, err := d.fn()
		if err != nil {
			return nil, fmt.Errorf("managedkafka: snapshot store: %w", err)
		}

		*d.dst = b
	}

	return snapshot.Encoded(snap)
}

// Restore rebuilds every cluster and topic under its original resource name.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap managedkafkaSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("managedkafka: parse snapshot: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	loads := []struct {
		src json.RawMessage
		fn  func([]byte) error
	}{
		{snap.Clusters, m.clusters.LoadSnapshot},
		{snap.Topics, m.topics.LoadSnapshot},
	}

	for _, l := range loads {
		if len(l.src) == 0 {
			continue
		}

		if err := l.fn(l.src); err != nil {
			return fmt.Errorf("managedkafka: restore store: %w", err)
		}
	}

	return nil
}
