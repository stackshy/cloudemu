package monitoring

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// monitoringSnapshot is the full serialized state of the OCI Monitoring mock.
// The metric store saves its own series. Alarms carry an exported form because
// alarmRecord has entirely unexported fields; notification channels are a
// fully-exported driver type and round-trip through the generic memstore
// helper. Alarms and channels are keyed by their OCID so a restore reinstates
// every entry under the same identity. The mutexes and *config.Options are
// intentionally not serialized.
type monitoringSnapshot struct {
	Metrics  json.RawMessage           `json:"metrics,omitempty"`
	Alarms   map[string]*alarmSnapshot `json:"alarms,omitempty"`
	Channels json.RawMessage           `json:"channels,omitempty"`
}

// alarmSnapshot mirrors alarmRecord, promoting its unexported fields to exported
// ones. OCIAlarmSpec and driver.AlarmHistoryEntry are fully exported, so the
// spec and the state-change history embed directly.
type alarmSnapshot struct {
	ID             string                     `json:"id"`
	Place          scope.Scope                `json:"place,omitempty"`
	Spec           OCIAlarmSpec               `json:"spec"`
	Status         string                     `json:"status,omitempty"`
	LifecycleState string                     `json:"lifecycleState,omitempty"`
	TimeCreated    time.Time                  `json:"timeCreated,omitempty"`
	TimeUpdated    time.Time                  `json:"timeUpdated,omitempty"`
	TimeTriggered  time.Time                  `json:"timeTriggered,omitempty"`
	BreachSince    time.Time                  `json:"breachSince,omitempty"`
	History        []driver.AlarmHistoryEntry `json:"history,omitempty"`
}

// Snapshot captures the mock's entire state as JSON. IncludeBodies is unused:
// Monitoring holds no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	channels, err := m.channels.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("monitoring: snapshot channels: %w", err)
	}

	metrics, err := m.metrics.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("monitoring: snapshot metrics: %w", err)
	}

	return snapshot.Encoded(monitoringSnapshot{
		Metrics:  metrics,
		Alarms:   m.snapshotAlarms(),
		Channels: channels,
	})
}

// snapshotAlarms promotes each stored alarm to its exported form. Callers hold
// m.mu.
func (m *Mock) snapshotAlarms() map[string]*alarmSnapshot {
	if m.alarms.Len() == 0 {
		return nil
	}

	out := make(map[string]*alarmSnapshot, m.alarms.Len())

	for id, a := range m.alarms.All() {
		out[id] = &alarmSnapshot{
			ID:             a.id,
			Place:          a.place,
			Spec:           a.spec,
			Status:         a.status,
			LifecycleState: a.lifecycleState,
			TimeCreated:    a.timeCreated,
			TimeUpdated:    a.timeUpdated,
			TimeTriggered:  a.timeTriggered,
			BreachSince:    a.breachSince,
			History:        append([]driver.AlarmHistoryEntry(nil), a.history...),
		}
	}

	return out
}

// Restore rebuilds the mock's state under the original identities: each metric
// series, alarm OCID and channel OCID is preserved, so a restored alarm's history
// and a restored series' samples come back intact.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap monitoringSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("monitoring: parse snapshot: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if len(snap.Metrics) != 0 {
		if err := m.metrics.Restore(snap.Metrics); err != nil {
			return fmt.Errorf("monitoring: %w", err)
		}
	}

	m.restoreAlarms(snap.Alarms)

	if len(snap.Channels) != 0 {
		if err := m.channels.LoadSnapshot(snap.Channels); err != nil {
			return fmt.Errorf("monitoring: restore channels: %w", err)
		}
	}

	return nil
}

// restoreAlarms reinstates each alarm under its original OCID. Callers hold m.mu.
func (m *Mock) restoreAlarms(alarms map[string]*alarmSnapshot) {
	for id, a := range alarms {
		m.alarms.Set(id, &alarmRecord{
			id:             a.ID,
			place:          a.Place,
			spec:           a.Spec,
			status:         a.Status,
			lifecycleState: a.LifecycleState,
			timeCreated:    a.TimeCreated,
			timeUpdated:    a.TimeUpdated,
			timeTriggered:  a.TimeTriggered,
			breachSince:    a.BreachSince,
			history:        append([]driver.AlarmHistoryEntry(nil), a.History...),
		})
	}
}
