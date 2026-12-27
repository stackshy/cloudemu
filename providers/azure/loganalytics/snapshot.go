package loganalytics

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/logging/driver"
)

var _ snapshot.Versioned = (*Mock)(nil)

// logAnalyticsSnapshot is the full serialized state of the Log Analytics mock:
// every workspace (log group) keyed by subscription, resource group and name, each carrying its info, its log
// streams (with their events), and its metric/subscription filters. logGroup and
// logStream are unexported, so they are promoted to exported forms; the filter
// stores hold exported driver values and round-trip through the generic memstore
// helper. Each logStream's mutex and the wired options/monitoring are
// intentionally not serialized.
type logAnalyticsSnapshot struct {
	Groups map[string]*logGroupSnapshot `json:"groups,omitempty"`
	// WorkspaceMeta and Children are the ARM-only workspace attributes and the
	// savedSearches/tables/dataExports children.
	WorkspaceMeta json.RawMessage `json:"workspaceMeta,omitempty"`
	Children      json.RawMessage `json:"children,omitempty"`
}

// logGroupSnapshot is the exported form of logGroup.
type logGroupSnapshot struct {
	Info          driver.LogGroupInfo           `json:"info"`
	Streams       map[string]*logStreamSnapshot `json:"streams,omitempty"`
	MetricFilters json.RawMessage               `json:"metricFilters,omitempty"`
	SubFilters    json.RawMessage               `json:"subFilters,omitempty"`
}

// logStreamSnapshot is the exported form of logStream; its mutex is excluded.
type logStreamSnapshot struct {
	Info   driver.LogStreamInfo `json:"info"`
	Events []driver.LogEvent    `json:"events,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures every workspace's full state as JSON. IncludeBodies is unused:
// the log events are the resource, so they are always captured.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	snap := logAnalyticsSnapshot{Groups: make(map[string]*logGroupSnapshot, m.groups.Len())}

	for name, g := range m.groups.All() {
		gs, err := snapshotGroup(g)
		if err != nil {
			return nil, err
		}

		snap.Groups[name] = gs
	}

	var err error

	if snap.WorkspaceMeta, err = m.arm.meta.Snapshot(); err != nil {
		return nil, fmt.Errorf("loganalytics: snapshot workspace metadata: %w", err)
	}

	if snap.Children, err = m.arm.children.Snapshot(); err != nil {
		return nil, fmt.Errorf("loganalytics: snapshot workspace children: %w", err)
	}

	return snapshot.Encoded(snap)
}

func snapshotGroup(g *logGroup) (*logGroupSnapshot, error) {
	gs := &logGroupSnapshot{
		Info:    g.info,
		Streams: make(map[string]*logStreamSnapshot, g.streams.Len()),
	}

	for name, s := range g.streams.All() {
		gs.Streams[name] = &logStreamSnapshot{Info: s.info, Events: append([]driver.LogEvent(nil), s.events...)}
	}

	mf, err := g.metricFilters.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("loganalytics: snapshot metric filters: %w", err)
	}

	sf, err := g.subFilters.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("loganalytics: snapshot subscription filters: %w", err)
	}

	gs.MetricFilters = mf
	gs.SubFilters = sf

	return gs, nil
}

// Restore rebuilds every workspace under its scoped key with its streams,
// events, and filters intact.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap logAnalyticsSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("loganalytics: parse snapshot: %w", err)
	}

	for key, gs := range snap.Groups {
		g, err := restoreGroup(gs, memstore.WithCounter(m.writes))
		if err != nil {
			return err
		}

		m.groups.Set(key, g)
	}

	return m.restoreARM(&snap)
}

func (m *Mock) restoreARM(snap *logAnalyticsSnapshot) error {
	if len(snap.WorkspaceMeta) > 0 {
		if err := m.arm.meta.LoadSnapshot(snap.WorkspaceMeta); err != nil {
			return fmt.Errorf("loganalytics: restore workspace metadata: %w", err)
		}
	}

	if len(snap.Children) > 0 {
		if err := m.arm.children.LoadSnapshot(snap.Children); err != nil {
			return fmt.Errorf("loganalytics: restore workspace children: %w", err)
		}
	}

	return nil
}

func restoreGroup(gs *logGroupSnapshot, counted memstore.Option) (*logGroup, error) {
	g := &logGroup{
		info:          gs.Info,
		streams:       memstore.New[*logStream](counted),
		metricFilters: memstore.New[*driver.MetricFilterInfo](counted),
		subFilters:    memstore.New[*driver.SubscriptionFilterInfo](counted),
	}

	for name, ss := range gs.Streams {
		g.streams.Set(name, &logStream{info: ss.Info, events: ss.Events})
	}

	if len(gs.MetricFilters) > 0 {
		if err := g.metricFilters.LoadSnapshot(gs.MetricFilters); err != nil {
			return nil, fmt.Errorf("loganalytics: restore metric filters: %w", err)
		}
	}

	if len(gs.SubFilters) > 0 {
		if err := g.subFilters.LoadSnapshot(gs.SubFilters); err != nil {
			return nil, fmt.Errorf("loganalytics: restore subscription filters: %w", err)
		}
	}

	return g, nil
}
