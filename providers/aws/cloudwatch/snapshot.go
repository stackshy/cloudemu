package cloudwatch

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

// cwSnapshot is the full serialized state of the CloudWatch mock. The alarm,
// composite-alarm, dashboard, metric-stream, notification-channel and
// anomaly-detector stores hold value types whose fields are all exported, so
// they round-trip through the generic memstore helper. The metric store saves
// its own series, and the alarm-history slice is captured in order. The mutexes,
// the wired SNS and EventBridge publishers, and *config.Options are not
// captured, and Restore tells the metric store which metrics the alarms read.
type cwSnapshot struct {
	Metrics          metricstore.Saved          `json:"metrics,omitzero"`
	Alarms           memstore.Frozen            `json:"alarms,omitzero"`
	CompositeAlarms  memstore.Frozen            `json:"compositeAlarms,omitzero"`
	Dashboards       memstore.Frozen            `json:"dashboards,omitzero"`
	MetricStreams    memstore.Frozen            `json:"metricStreams,omitzero"`
	Channels         memstore.Frozen            `json:"channels,omitzero"`
	AnomalyDetectors memstore.Frozen            `json:"anomalyDetectors,omitzero"`
	History          []driver.AlarmHistoryEntry `json:"history,omitempty"`
}

// Snapshot captures the mock's entire state as JSON. IncludeBodies is unused. CloudWatch holds no
// bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	var snap cwSnapshot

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

func (m *Mock) snapshotStores(snap *cwSnapshot) {
	snap.Alarms = m.alarms.Freeze()
	snap.CompositeAlarms = m.compositeAlarms.Freeze()
	snap.Dashboards = m.dashboards.Freeze()
	snap.MetricStreams = m.metricStreams.Freeze()
	snap.Channels = m.channels.Freeze()
	snap.AnomalyDetectors = m.anomalyDetectors.Freeze()
}

// Restore rebuilds the mock's state under the original identities: alarms,
// composite alarms, dashboards, and channels come back under their names, and
// metric series under their namespace, name and dimensions.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap cwSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("cloudwatch: parse snapshot: %w", err)
	}

	if snap.Metrics != nil {
		if err := m.metrics.Restore(snap.Metrics); err != nil {
			return fmt.Errorf("cloudwatch: %w", err)
		}
	}

	m.mu.Lock()
	m.history = append(m.history, snap.History...)
	m.mu.Unlock()

	m.alarmMu.Lock()
	defer m.alarmMu.Unlock()

	if err := m.restoreStores(&snap); err != nil {
		return err
	}

	for name, a := range m.alarms.All() {
		m.metrics.Watch(name, alarmMetrics(a))
	}

	return nil
}

func (m *Mock) restoreStores(snap *cwSnapshot) error {
	loads := []struct {
		src memstore.Frozen
		fn  func(memstore.Frozen) error
	}{
		{snap.Alarms, m.alarms.Thaw},
		{snap.CompositeAlarms, m.compositeAlarms.Thaw},
		{snap.Dashboards, m.dashboards.Thaw},
		{snap.MetricStreams, m.metricStreams.Thaw},
		{snap.Channels, m.channels.Thaw},
		{snap.AnomalyDetectors, m.anomalyDetectors.Thaw},
	}

	for _, l := range loads {
		if err := l.fn(l.src); err != nil {
			return fmt.Errorf("cloudwatch: restore store: %w", err)
		}
	}

	return nil
}
