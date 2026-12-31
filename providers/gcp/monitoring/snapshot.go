package monitoring

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/monitoring/metricstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// monitoringSnapshot is the full serialized state of the Cloud Monitoring mock.
// The alarm and channel stores hold value types whose fields are all exported,
// so they round-trip through the generic memstore helper. The metric store
// saves its own series. The alarm-history log is captured in order. The mutex,
// the wired webhook deliverer and Pub/Sub publisher, and *config.Options are
// intentionally not captured, and Restore tells the metric store
// which metrics the alarms read.
type monitoringSnapshot struct {
	Metrics  metricstore.Saved `json:"metrics,omitzero"`
	Alarms   memstore.Frozen   `json:"alarms,omitzero"`
	Channels memstore.Frozen   `json:"channels,omitzero"`
	// Resources holds the Cloud Monitoring documents (policies, descriptors,
	// uptime checks, groups, services, snoozes, channel details).
	Resources memstore.Frozen            `json:"resources,omitzero"`
	History   []driver.AlarmHistoryEntry `json:"history,omitempty"`
}

// Snapshot captures the mock's entire state as JSON. IncludeBodies is unused:
// Cloud Monitoring holds no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	var snap monitoringSnapshot

	m.mu.RLock()
	if len(m.history) > 0 {
		snap.History = make([]driver.AlarmHistoryEntry, len(m.history))
		copy(snap.History, m.history)
	}
	m.mu.RUnlock()

	m.alarmMu.Lock()
	m.snapshotStores(&snap)
	m.alarmMu.Unlock()

	snap.Metrics = m.metrics.Freeze()

	return snapshot.Value(snap), nil
}

func (m *Mock) snapshotStores(snap *monitoringSnapshot) {
	snap.Alarms = m.alarms.Freeze()
	snap.Channels = m.channels.Freeze()
	snap.Resources = m.resources.Freeze()
}

// Restore rebuilds the mock's state under the original identities: alarms and
// channels come back under their keys, and metric series under their namespace,
// name and dimensions.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap monitoringSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("gcp monitoring: parse snapshot: %w", err)
	}

	// The webhooks queued or in flight belong to the state being replaced.
	m.webhooks.Reset()

	if snap.Metrics != nil {
		if err := m.metrics.Restore(snap.Metrics); err != nil {
			return fmt.Errorf("gcp monitoring: %w", err)
		}
	}

	m.mu.Lock()
	if len(snap.History) > 0 {
		m.history = append(m.history, snap.History...)
	}
	m.mu.Unlock()

	m.alarmMu.Lock()
	defer m.alarmMu.Unlock()

	if err := m.restoreStores(&snap); err != nil {
		return err
	}

	for name, a := range m.alarms.All() {
		m.metrics.Watch(name, m.alarmMetrics(a))
	}

	return nil
}

func (m *Mock) restoreStores(snap *monitoringSnapshot) error {
	loads := []struct {
		src memstore.Frozen
		fn  func(memstore.Frozen) error
	}{
		{snap.Alarms, m.alarms.Thaw},
		{snap.Channels, m.channels.Thaw},
		{snap.Resources, m.resources.Thaw},
	}

	for _, l := range loads {
		if err := l.fn(l.src); err != nil {
			return fmt.Errorf("gcp monitoring: restore store: %w", err)
		}
	}

	return nil
}
