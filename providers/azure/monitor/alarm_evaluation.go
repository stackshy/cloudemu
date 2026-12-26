package monitor

import (
	"context"
	"fmt"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/monitoring/alarmeval"
	"github.com/stackshy/cloudemu/v2/internal/monitoring/metricstore"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// alertFire is one transition into ALARM waiting for its action groups. It
// holds a copy of the rule so delivery can run after alarmMu is released.
type alertFire struct {
	alarm    alarmData
	newState string
	now      time.Time
}

// Tick evaluates every alert rule that is due at now and applies the metric
// retention, also to series nothing reads. It reports whether any of that
// changed state.
func (m *Mock) Tick(ctx context.Context, now time.Time) bool {
	changed := m.evaluateDue(ctx, now)

	return m.metrics.Compact(now) || changed
}

// TickPhase runs the alert rules after the services that publish metrics in the same tick.
func (*Mock) TickPhase() int { return config.TickPhaseMonitor }

// evaluateDue evaluates each alert rule whose evaluation interval has passed
// since it was last evaluated. It reports whether any rule changed state.
func (m *Mock) evaluateDue(ctx context.Context, now time.Time) bool {
	var (
		fires   []*alertFire
		changed bool
	)

	m.alarmMu.Lock()

	for _, a := range m.alarms.All() {
		if !alarmeval.Due(a.LastEvaluatedAt, now, alarmeval.EvaluationInterval(a.Period, a.EvaluationPeriods)) {
			continue
		}

		next, fire := m.evaluateStoredLocked(a, now)
		fires = append(fires, fire)
		changed = changed || next.State != a.State
	}

	m.alarmMu.Unlock()

	m.deliver(ctx, fires)

	return changed
}

// evaluateMetricAlarms evaluates, right away, every alert rule on one of the
// given metrics.
func (m *Mock) evaluateMetricAlarms(ctx context.Context, metrics map[metricstore.Metric]bool) {
	now := m.opts.Clock.Now()

	var fires []*alertFire

	m.alarmMu.Lock()

	for _, name := range m.metrics.Watchers(metrics) {
		if a, ok := m.alarms.Get(name); ok {
			_, fire := m.evaluateStoredLocked(a, now)
			fires = append(fires, fire)
		}
	}

	m.alarmMu.Unlock()

	m.deliver(ctx, fires)
}

// alarmParams projects an alert rule's thresholds onto the shared evaluator's Params.
func alarmParams(alarm *alarmData) alarmeval.Params {
	return alarmeval.Params{
		Period:             periodOrDefault(alarm.Period),
		EvaluationPeriods:  alarm.EvaluationPeriods,
		DatapointsToAlarm:  alarm.DatapointsToAlarm,
		Stat:               alarm.Stat,
		ComparisonOperator: alarm.ComparisonOperator,
		Threshold:          alarm.Threshold,
		TreatMissingData:   alarm.TreatMissingData,
	}
}

// alarmDatums reads the data an evaluation at now looks at. The data has whole
// minutes and so do the periods, so the window holds the same minutes whenever
// in a minute the alert is evaluated.
func (m *Mock) alarmDatums(
	namespace, name string, dims map[string]string, unit string, params *alarmeval.Params, now time.Time,
) []driver.MetricDatum {
	match := func(have map[string]string) bool { return matchAlarmDimensions(have, dims) }

	// The window ends with now; the end of a read is exclusive.
	return m.datums(namespace, name, unit, match, params.WindowStart(now), now.Add(1), params.Period)
}

// evaluateStoredLocked evaluates the stored alert rule a at now on a copy, stores
// the copy and returns it. The caller holds alarmMu, so nothing writes the
// alert rule in between.
func (m *Mock) evaluateStoredLocked(a *alarmData, now time.Time) (*alarmData, *alertFire) {
	next := a.Clone()
	fire := m.evaluateLocked(next, now)
	m.alarms.Set(next.Name, next)

	return next, fire
}

// evaluateLocked evaluates one alert rule at now and applies the result to
// alarm, which is not stored yet. The
// caller holds alarmMu.
func (m *Mock) evaluateLocked(alarm *alarmData, now time.Time) *alertFire {
	if len(alarm.Criteria) > 0 {
		return m.evaluateCriteriaLocked(alarm, now)
	}

	params := alarmParams(alarm)
	at := params.EvaluationTime(now)

	filtered := m.alarmDatums(alarm.Namespace, alarm.MetricName, alarm.Dimensions, alarm.Unit, &params, at)
	out := alarmeval.EvaluateWindow(filtered, &params, at)

	alarm.LastEvaluatedAt = now

	if out.Retain {
		return nil
	}

	return m.transitionLocked(alarm, out.State, out.Reason, now)
}

// transitionLocked moves an alert rule to newState and records a history
// entry. Nothing happens when the state is unchanged. A move into ALARM
// returns the action groups to fire. The caller holds alarmMu.
func (m *Mock) transitionLocked(alarm *alarmData, newState, reason string, now time.Time) *alertFire {
	oldState := alarm.State
	if oldState == newState {
		return nil
	}

	m.appendHistory(alarm.Name, oldState, newState, reason, now)

	alarm.State = newState
	alarm.StateReason = reason
	alarm.StateUpdatedTimestamp = now
	alarm.StateTransitionedTimestamp = now

	if newState != alarmeval.StateAlarm {
		return nil
	}

	return &alertFire{alarm: *alarm, newState: newState, now: now}
}

// deliver fires the action groups of each pending transition. Callers must
// not hold alarmMu or mu, because a receiver may call back into this mock.
func (m *Mock) deliver(ctx context.Context, fires []*alertFire) {
	for _, f := range fires {
		if f != nil {
			m.fireActionGroups(ctx, &f.alarm, f.newState, f.now)
		}
	}
}

// evaluateCriteriaLocked evaluates each criterion of a multi-criteria alert.
// The alert is in ALARM when every criterion is, OK when any criterion is OK,
// and INSUFFICIENT_DATA otherwise. A criterion whose missing data is ignored
// keeps its last state. The caller holds alarmMu.
func (m *Mock) evaluateCriteriaLocked(alarm *alarmData, now time.Time) *alertFire {
	breached, ok := 0, 0

	for i := range alarm.Criteria {
		c := &alarm.Criteria[i]

		params := alarmParams(alarm)
		params.Stat = c.Stat
		params.ComparisonOperator = c.ComparisonOperator
		params.Threshold = c.Threshold
		at := params.EvaluationTime(now)

		filtered := m.alarmDatums(c.Namespace, c.MetricName, c.Dimensions, alarm.Unit, &params, at)
		if out := alarmeval.EvaluateWindow(filtered, &params, at); !out.Retain {
			c.State = out.State
		}

		switch c.State {
		case alarmeval.StateAlarm:
			breached++
		case alarmeval.StateOK:
			ok++
		}
	}

	alarm.LastEvaluatedAt = now

	switch {
	case breached == len(alarm.Criteria):
		return m.transitionLocked(alarm, alarmeval.StateAlarm, fmt.Sprintf("All %d criteria are met", breached), now)
	case ok > 0:
		return m.transitionLocked(alarm, alarmeval.StateOK, fmt.Sprintf("%d of %d criteria are not met", ok, len(alarm.Criteria)), now)
	default:
		return m.transitionLocked(alarm, alarmeval.StateInsufficientData, "Insufficient data for the alert criteria", now)
	}
}
