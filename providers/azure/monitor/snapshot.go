package monitor

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/monitoring/metricstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// monitorSnapshot is the full serialized state of the Azure Monitor mock. The
// alarm, channel, and action-group stores hold value types whose fields are all
// exported, so they round-trip through the generic memstore helper. The metric
// store saves its own series. The alarm-history, action-group-delivery and
// activity logs are captured in order. The mutex, the wired webhook deliverer,
// and *config.Options are intentionally not captured, and Restore tells the
// metric store which metrics the alerts read.
type monitorSnapshot struct {
	Metrics      metricstore.Saved          `json:"metrics,omitzero"`
	Alarms       memstore.Frozen            `json:"alarms,omitzero"`
	Channels     memstore.Frozen            `json:"channels,omitzero"`
	ActionGroups memstore.Frozen            `json:"actionGroups,omitzero"`
	Deliveries   []ActionGroupDelivery      `json:"deliveries,omitempty"`
	History      []driver.AlarmHistoryEntry `json:"history,omitempty"`
	ActivityLog  []driver.ActivityLogEvent  `json:"activityLog,omitempty"`
}

// Snapshot captures the mock's entire state as JSON. IncludeBodies is unused:
// Azure Monitor holds no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	var snap monitorSnapshot

	m.mu.RLock()
	if len(m.history) > 0 {
		snap.History = make([]driver.AlarmHistoryEntry, len(m.history))
		copy(snap.History, m.history)
	}

	if len(m.deliveries) > 0 {
		snap.Deliveries = make([]ActionGroupDelivery, len(m.deliveries))
		copy(snap.Deliveries, m.deliveries)
	}
	m.mu.RUnlock()

	m.activityMu.Lock()
	snap.ActivityLog = slices.Clone(m.activityLog)
	m.activityMu.Unlock()

	m.alarmMu.Lock()
	m.snapshotStores(&snap)
	m.alarmMu.Unlock()

	snap.Metrics = m.metrics.Freeze()

	return snapshot.Value(snap), nil
}

func (m *Mock) snapshotStores(snap *monitorSnapshot) {
	snap.Alarms = m.alarms.Freeze()
	snap.Channels = m.channels.Freeze()
	snap.ActionGroups = m.actionGroups.Freeze()
}

// Restore rebuilds the mock's state under the original identities: alarms,
// channels, and action groups come back under their keys, and metric series under
// their namespace, name and dimensions.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap monitorSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("azure monitor: parse snapshot: %w", err)
	}

	// The webhooks queued or in flight belong to the state being replaced.
	m.webhooks.Reset()

	if snap.Metrics != nil {
		if err := m.metrics.Restore(snap.Metrics); err != nil {
			return fmt.Errorf("azure monitor: %w", err)
		}
	}

	m.mu.Lock()
	if len(snap.History) > 0 {
		m.history = append(m.history, snap.History...)
	}

	if len(snap.Deliveries) > 0 {
		m.deliveries = append(m.deliveries, snap.Deliveries...)
	}
	m.mu.Unlock()

	m.activityMu.Lock()
	m.activityLog = append(m.activityLog, snap.ActivityLog...)
	m.activityMu.Unlock()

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

func (m *Mock) restoreStores(snap *monitorSnapshot) error {
	loads := []struct {
		src memstore.Frozen
		fn  func(memstore.Frozen) error
	}{
		{snap.Alarms, m.alarms.Thaw},
		{snap.Channels, m.channels.Thaw},
		{snap.ActionGroups, m.actionGroups.Thaw},
	}

	for _, l := range loads {
		if err := l.fn(l.src); err != nil {
			return fmt.Errorf("azure monitor: restore store: %w", err)
		}
	}

	return nil
}
