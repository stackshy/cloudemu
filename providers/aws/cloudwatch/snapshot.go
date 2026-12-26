package cloudwatch

import (
	"context"
	"encoding/json"
	"fmt"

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
	Metrics          json.RawMessage            `json:"metrics,omitempty"`
	Alarms           json.RawMessage            `json:"alarms,omitempty"`
	CompositeAlarms  json.RawMessage            `json:"compositeAlarms,omitempty"`
	Dashboards       json.RawMessage            `json:"dashboards,omitempty"`
	MetricStreams    json.RawMessage            `json:"metricStreams,omitempty"`
	Channels         json.RawMessage            `json:"channels,omitempty"`
	AnomalyDetectors json.RawMessage            `json:"anomalyDetectors,omitempty"`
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
	err := m.snapshotStores(&snap)
	m.alarmMu.Unlock()

	if err != nil {
		return nil, err
	}

	if snap.Metrics, err = m.metrics.Snapshot(); err != nil {
		return nil, fmt.Errorf("cloudwatch: snapshot metrics: %w", err)
	}

	return snapshot.Encoded(snap)
}

func (m *Mock) snapshotStores(snap *cwSnapshot) error {
	dumps := []struct {
		dst *json.RawMessage
		fn  func() ([]byte, error)
	}{
		{&snap.Alarms, m.alarms.Snapshot},
		{&snap.CompositeAlarms, m.compositeAlarms.Snapshot},
		{&snap.Dashboards, m.dashboards.Snapshot},
		{&snap.MetricStreams, m.metricStreams.Snapshot},
		{&snap.Channels, m.channels.Snapshot},
		{&snap.AnomalyDetectors, m.anomalyDetectors.Snapshot},
	}

	for _, d := range dumps {
		b, err := d.fn()
		if err != nil {
			return fmt.Errorf("cloudwatch: snapshot store: %w", err)
		}

		*d.dst = b
	}

	return nil
}

// Restore rebuilds the mock's state under the original identities: alarms,
// composite alarms, dashboards, and channels come back under their names, and
// metric series under their namespace, name and dimensions.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap cwSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("cloudwatch: parse snapshot: %w", err)
	}

	if len(snap.Metrics) > 0 {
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
		src json.RawMessage
		fn  func([]byte) error
	}{
		{snap.Alarms, m.alarms.LoadSnapshot},
		{snap.CompositeAlarms, m.compositeAlarms.LoadSnapshot},
		{snap.Dashboards, m.dashboards.LoadSnapshot},
		{snap.MetricStreams, m.metricStreams.LoadSnapshot},
		{snap.Channels, m.channels.LoadSnapshot},
		{snap.AnomalyDetectors, m.anomalyDetectors.LoadSnapshot},
	}

	for _, l := range loads {
		if len(l.src) == 0 {
			continue
		}

		if err := l.fn(l.src); err != nil {
			return fmt.Errorf("cloudwatch: restore store: %w", err)
		}
	}

	return nil
}
