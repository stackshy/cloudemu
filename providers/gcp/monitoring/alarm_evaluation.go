package monitoring

import (
	"context"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/monitoring/alarmeval"
	"github.com/stackshy/cloudemu/v2/internal/monitoring/metricstore"
)

// incidentFire is one policy transition waiting for channel delivery. It holds
// a copy of the policy so delivery can run after alarmMu is released.
type incidentFire struct {
	alarm    alarmData
	newState string
	now      time.Time
	// incident is the message of an alert policy's own incident. An alarm of
	// the portable API has none and is described by its state change.
	incident *incidentBody
}

// Tick evaluates every alert policy that is due at now and applies the metric
// retention, also to series nothing reads. It reports whether any of that
// changed state.
func (m *Mock) Tick(_ context.Context, now time.Time) bool {
	changed := m.evaluateDue(now)

	return m.metrics.Compact(now) || changed
}

// evaluateDue evaluates each alert policy whose evaluation interval has
// passed since it was last evaluated. It reports whether any policy changed.
func (m *Mock) evaluateDue(now time.Time) bool {
	var (
		fires   []*incidentFire
		changed bool
	)

	m.alarmMu.Lock()

	for _, a := range m.alarms.All() {
		if alarmeval.Due(a.LastEvaluatedAt, now, alarmeval.EvaluationInterval(a.Period, a.EvaluationPeriods)) {
			next, fired := m.evaluateStoredLocked(a, now)
			fires = append(fires, fired...)
			changed = changed || next.State != a.State || len(fired) > 0
		}
	}

	m.alarmMu.Unlock()

	m.deliver(fires)

	return changed
}

// evaluateMetricAlarms evaluates, right away, every alert policy on one of
// the given metrics. The empty metric adds the policies whose filter does not
// name a metric in full.
func (m *Mock) evaluateMetricAlarms(metrics map[metricstore.Metric]bool) {
	now := m.opts.Clock.Now()
	metrics[metricstore.Metric{}] = true

	var fires []*incidentFire

	m.alarmMu.Lock()

	for _, name := range m.metrics.Watchers(metrics) {
		if a, ok := m.alarms.Get(name); ok {
			_, fired := m.evaluateStoredLocked(a, now)
			fires = append(fires, fired...)
		}
	}

	m.alarmMu.Unlock()

	m.deliver(fires)
}

// evaluateStoredLocked evaluates the stored alert policy a at now on a copy, stores
// the copy and returns it. The caller holds alarmMu, so nothing writes the
// alert policy in between.
func (m *Mock) evaluateStoredLocked(a *alarmData, now time.Time) (*alarmData, []*incidentFire) {
	next := a.Clone()
	fires := m.evaluateLocked(next, now)
	m.alarms.Set(next.Name, next)

	return next, fires
}

// evaluateLocked evaluates one alert policy at now and applies the result to
// alarm, which is not stored yet.
// The caller holds alarmMu.
func (m *Mock) evaluateLocked(alarm *alarmData, now time.Time) []*incidentFire {
	if p := m.policies[alarm.Name]; p != nil && len(p.conditions) > 0 {
		return m.evaluatePolicyLocked(alarm, p, now)
	}

	params := alarmeval.Params{
		Period:             periodOrDefault(alarm.Period),
		EvaluationPeriods:  alarm.EvaluationPeriods,
		DatapointsToAlarm:  alarm.DatapointsToAlarm,
		Stat:               alarm.Stat,
		ComparisonOperator: alarm.ComparisonOperator,
		Threshold:          alarm.Threshold,
		TreatMissingData:   alarm.TreatMissingData,
	}
	at := params.EvaluationTime(now)

	match := func(dims map[string]string) bool { return alarmeval.MatchAlarmDimensions(dims, alarm.Dimensions) }
	// The window ends with at; the end of a read is exclusive.
	filtered := m.datums(alarm.Namespace, alarm.MetricName, alarm.Unit, match, params.WindowStart(at), at.Add(1), params.Period)
	out := alarmeval.EvaluateWindow(filtered, &params, at)

	alarm.LastEvaluatedAt = now

	if out.Retain {
		return nil
	}

	return []*incidentFire{m.transitionLocked(alarm, out.State, out.Reason, now)}
}

// transitionLocked moves an alert policy to newState and records a history
// entry. Nothing happens when the state is unchanged. A change returns the
// delivery to run. The caller holds alarmMu.
func (m *Mock) transitionLocked(alarm *alarmData, newState, reason string, now time.Time) *incidentFire {
	oldState := alarm.State
	if oldState == newState {
		return nil
	}

	m.appendHistory(alarm.Name, oldState, newState, reason, now)

	alarm.State = newState
	alarm.StateReason = reason
	alarm.StateUpdatedTimestamp = now
	alarm.StateTransitionedTimestamp = now

	return &incidentFire{alarm: *alarm, newState: newState, now: now}
}

// deliver sends each pending incident to its channels. Incidents open on ALARM
// and close on OK. Callers must not hold alarmMu or mu, because a channel
// may call back into this mock.
func (m *Mock) deliver(fires []*incidentFire) {
	for _, f := range fires {
		if f != nil {
			m.fireNotificationChannels(f)
		}
	}
}
