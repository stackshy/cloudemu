package rds

import (
	"context"
	"sort"
	"time"

	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// metricInterval is how often each running instance publishes its AWS/RDS
// metrics (RDS publishes instance metrics at 1-minute granularity).
const metricInterval = time.Minute

// Tick publishes the AWS/RDS instance metrics for every available instance
// whose last sample is at least a minute old. A lifecycle emission counts as a
// sample, so create followed by an immediate Tick publishes once. It reports
// whether it published. It has the config.Tickable signature used by the serve
// scheduler; library mode never calls it, so tests drive it with a FakeClock.
func (m *Mock) Tick(_ context.Context, now time.Time) bool {
	applied := m.applyDueMaintenance(now)
	if m.monitoring == nil {
		return applied
	}

	type target struct{ id, engine string }

	var due []target

	m.mu.RLock()
	live := make(map[string]struct{}, m.instances.Len())

	//nolint:gocritic // map values are sized for accuracy; copy is unavoidable when ranging the store snapshot.
	for _, inst := range m.instances.All() {
		live[inst.ID] = struct{}{}

		if m.settleInstanceState(inst.ID, inst.State) == rdsdriver.StateAvailable {
			due = append(due, target{inst.ID, inst.Engine})
		}
	}
	m.mu.RUnlock()

	sort.Slice(due, func(i, j int) bool { return due[i].id < due[j].id })

	var data []mondriver.MetricDatum

	m.sampleMu.Lock()
	for id := range m.lastSample {
		if _, ok := live[id]; !ok {
			delete(m.lastSample, id)
		}
	}

	for _, t := range due {
		if last, ok := m.lastSample[t.id]; ok && now.Sub(last) < metricInterval {
			continue
		}

		m.lastSample[t.id] = now
		data = append(data, instanceMetricData(t.id, t.engine, cpuMetricRunning, connectionsRunning, now)...)
	}
	m.sampleMu.Unlock()

	if len(data) == 0 {
		return applied
	}

	_ = m.monitoring.PutMetricData(context.Background(), data)

	return true
}
