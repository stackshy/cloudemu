package monitoring

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/monitoring/alarmeval"
	"github.com/stackshy/cloudemu/v2/internal/monitoring/metricstore"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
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
func (m *Mock) Tick(ctx context.Context, now time.Time) bool {
	changed := m.evaluateDue(ctx, now)

	return m.metrics.Compact(now) || changed
}

// TickPhase runs the alert policies after the services that publish metrics in the same tick.
func (*Mock) TickPhase() int { return config.TickPhaseMonitor }

// evaluateDue evaluates each alert policy whose evaluation interval has
// passed since it was last evaluated. It reports whether any policy changed.
func (m *Mock) evaluateDue(ctx context.Context, now time.Time) bool {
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

	m.deliver(ctx, fires)

	return changed
}

// evaluateMetricAlarms evaluates, right away, every alert policy on one of
// the given metrics. The empty metric adds the policies whose filter does not
// name a metric in full.
func (m *Mock) evaluateMetricAlarms(ctx context.Context, metrics map[metricstore.Metric]bool) {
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

	m.deliver(ctx, fires)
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
	if p := m.policyOf(alarm); p != nil {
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
func (m *Mock) deliver(ctx context.Context, fires []*incidentFire) {
	for _, f := range fires {
		if f != nil {
			m.fireNotificationChannels(ctx, f)
		}
	}
}

const (
	// rawLookBack is how old the newest point of a condition without an
	// aligner may be before the data counts as missing.
	rawLookBack = 10 * time.Minute
	// absenceMemory is how long an absence condition remembers a series.
	absenceMemory = 24 * time.Hour
)

// incident is one open incident of an alert policy: a time series that
// violates one of its conditions.
type incident struct {
	ID            string
	Condition     string
	ConditionName string
	Series        string
	Resource      string
	Metric        string
	StartedAt     time.Time
}

// violation is a time series that violates a condition now.
type violation struct {
	condition        *alertCondition
	series           string
	resource, metric string
}

func (v *violation) isOf(i *incident) bool {
	return i.Condition == v.condition.name && i.Series == v.series
}

// policyOf returns the policy an alarm follows, or nil when it is not the alarm
// of an alert policy or that has no condition to evaluate.
func (m *Mock) policyOf(alarm *alarmData) *alertPolicy {
	r, ok := m.resources.Get(alarm.Policy)
	if !ok {
		return nil
	}

	p := readPolicy(r.Doc)
	if len(p.conditions) == 0 {
		return nil
	}

	return p
}

// alarmMetrics lists the metrics an alarm reads.
func (m *Mock) alarmMetrics(alarm *alarmData) []metricstore.Metric {
	if p := m.policyOf(alarm); p != nil {
		return p.metrics()
	}

	return []metricstore.Metric{{Namespace: alarm.Namespace, Name: alarm.MetricName}}
}

// unwatchLocked drops an alarm from the index of the metric store, before it or
// its policy changes. The caller holds alarmMu.
func (m *Mock) unwatchLocked(name string) {
	if a, ok := m.alarms.Get(name); ok {
		m.metrics.Unwatch(name, m.alarmMetrics(a))
	}
}

// setPolicy stores the changed document of a policy and makes its alarm follow
// it. The state and the incidents stay until the next evaluation.
func (m *Mock) setPolicy(name string, r *resource) {
	cfg := readPolicy(r.Doc).alarmConfig(r.Doc)

	m.alarmMu.Lock()
	defer m.alarmMu.Unlock()

	m.unwatchLocked(cfg.Name)
	m.resources.Set(name, r)

	a, ok := m.alarms.Get(cfg.Name)
	if !ok {
		return
	}

	next := a.Clone()
	next.Namespace, next.MetricName, next.AlarmActions = cfg.Namespace, cfg.MetricName, cfg.AlarmActions
	next.ComparisonOperator, next.Threshold = cfg.ComparisonOperator, cfg.Threshold

	m.alarms.Set(next.Name, next)
	m.metrics.Watch(next.Name, m.alarmMetrics(next))
}

// evaluatePolicyLocked evaluates the conditions of a policy at now. It opens an
// incident for each new violation, closes those that ended and applies the
// result to alarm, which is not stored yet. The caller holds alarmMu.
func (m *Mock) evaluatePolicyLocked(alarm *alarmData, p *alertPolicy, now time.Time) []*incidentFire {
	alarm.LastEvaluatedAt = now

	if !p.enabled {
		return nil
	}

	var (
		met    [][]violation
		seen   bool
		fires  []*incidentFire
		before = alarm.Incidents
		paused = m.snoozed(p.name, now)
	)

	for i := range p.conditions {
		violating, series := m.violations(p, &p.conditions[i], before, now)
		met, seen = append(met, violating), seen || series > 0
	}

	violating := p.combine(met)
	alarm.Incidents = nil

	for i := range before {
		if slices.ContainsFunc(violating, func(v violation) bool { return v.isOf(&before[i]) }) {
			alarm.Incidents = append(alarm.Incidents, before[i])
		} else {
			fires = append(fires, policyFire(alarm, p, &before[i], alarmeval.StateOK, now))
		}
	}

	for i := range violating {
		v := &violating[i]
		known := slices.ContainsFunc(before, func(o incident) bool { return v.isOf(&o) })

		if paused || known {
			continue
		}

		opened := incident{
			ID: idgen.GenerateID("incident-"), Condition: v.condition.name, ConditionName: v.condition.displayName,
			Series: v.series, Resource: v.resource, Metric: v.metric, StartedAt: now,
		}
		alarm.Incidents = append(alarm.Incidents, opened)
		fires = append(fires, policyFire(alarm, p, &opened, alarmeval.StateAlarm, now))
	}

	return append(fires, m.applyPolicyState(alarm, seen || len(before) > 0, len(before) == 0, now)...)
}

// applyPolicyState sets the state that follows from the open incidents. seen
// says whether any condition has data. A policy whose ALARM state was set by
// hand has no incident to close, so the change itself is what gets delivered.
func (m *Mock) applyPolicyState(alarm *alarmData, seen, byHand bool, now time.Time) []*incidentFire {
	state := alarmeval.StateInsufficientData

	switch {
	case len(alarm.Incidents) > 0:
		state = alarmeval.StateAlarm
	case seen:
		state = alarmeval.StateOK
	}

	old := alarm.State
	fire := m.transitionLocked(alarm, state, incidentsReason(alarm.Incidents), now)

	if byHand && old == alarmeval.StateAlarm {
		return []*incidentFire{fire}
	}

	return nil
}

// violations returns the series that violate c at now, or none while its
// trigger is not reached, and how many series the condition reads.
func (m *Mock) violations(p *alertPolicy, c *alertCondition, open []incident, now time.Time) (out []violation, series int) {
	project := projectOf(p.name)
	known := m.conditionSeries(project, c)
	points := map[string][]driver.GCPPoint{}

	if !c.absent {
		points = m.conditionPoints(project, c, now)
	}

	for _, id := range slices.Sorted(maps.Keys(known)) {
		s := known[id]
		v := violation{condition: c, series: id, resource: s.resource, metric: s.metric}
		isOpen := slices.ContainsFunc(open, func(o incident) bool { return v.isOf(&o) })

		// Without new data an incident ends after autoClose.
		if age := now.Sub(s.newest); c.violated(points[id], now) || (age < p.autoClose && c.heldWithoutData(points[id], age, isOpen)) {
			out = append(out, v)
		}
	}

	if !c.triggered(len(out), len(known)) {
		return nil, len(known)
	}

	return out, len(known)
}

// knownSeries is a series a condition reads, after its aggregations.
type knownSeries struct {
	resource, metric string
	newest           time.Time
}

// conditionSeries lists every series the condition reads, by id, with the time
// of its newest data. A reduced series has the newest data of its parts.
func (m *Mock) conditionSeries(project string, c *alertCondition) map[string]knownSeries {
	out := map[string]knownSeries{}

	series := m.matchStored(project, c.clauses)

	for i := range series {
		of := &series[i].id
		s := &driver.GCPTimeSeries{
			MetricType: of.metricType, MetricLabels: of.metricLabels, ResourceType: of.resourceType, ResourceLabels: of.resourceLabels,
		}

		for _, agg := range []*driver.GCPAggregation{c.primary, c.secondary} {
			if agg != nil && agg.CrossSeriesReducer != "" && agg.CrossSeriesReducer != reduceNone {
				s = groupOf(s, "", agg.GroupByFields)
			}
		}

		id := groupID(s)
		resource := strings.Trim(s.ResourceType+","+incidentResourceID(s.ResourceLabels), ",")
		known := knownSeries{resource: resource, metric: s.MetricType, newest: series[i].Newest}

		if prev, ok := out[id]; ok && prev.newest.After(known.newest) {
			known.newest = prev.newest
		}

		out[id] = known
	}

	return out
}

// conditionPoints returns, by series id, the points that decide a threshold
// condition at now, newest first. A series whose data is missing at now is left
// out. The last point is the one at the start of the condition's duration.
func (m *Mock) conditionPoints(project string, c *alertCondition, now time.Time) map[string][]driver.GCPPoint {
	out := map[string][]driver.GCPPoint{}

	if c.primary == nil {
		for _, s := range m.querySeries(project, c, now.Add(-c.duration-rawLookBack), now) {
			if s.Points[0].EndTime.After(now.Add(-rawLookBack)) {
				out[groupID(&s)] = s.Points
			}
		}

		return out
	}

	start := now.Add(-c.duration)

	for _, s := range m.querySeries(project, c, start, now) {
		if s.Points[0].EndTime.Equal(now) {
			out[groupID(&s)] = s.Points
		}
	}

	// The windows step back from now, so they may skip the start.
	if c.duration%c.primary.AlignmentPeriod != 0 {
		for _, s := range m.querySeries(project, c, start, start) {
			if id := groupID(&s); out[id] != nil {
				out[id] = append(out[id], s.Points...)
			}
		}
	}

	return out
}

// querySeries reads the series of a condition with its aggregations. An
// aligner that does not fit the metric yields no data.
func (m *Mock) querySeries(project string, c *alertCondition, start, end time.Time) []driver.GCPTimeSeries {
	q := &driver.GCPTimeSeriesQuery{Project: project, StartTime: start, EndTime: end, Aggregation: c.primary, Secondary: c.secondary}
	groups, _ := m.collectSeries(q, c.clauses, start)

	out, err := aggregate(sortedSeries(groups), q, start)
	if err != nil {
		return nil
	}

	return out
}

// heldWithoutData reports whether a series without points at now violates the
// condition. age is how old its newest data is, and isOpen says whether it has
// an incident.
func (c *alertCondition) heldWithoutData(points []driver.GCPPoint, age time.Duration, isOpen bool) bool {
	switch {
	case c.absent:
		return age >= c.duration && (isOpen || age < absenceMemory)
	case len(points) > 0 || c.missing == missingInactive:
		return false
	default:
		return isOpen || c.missing == missingActive
	}
}

// violated reports whether points, newest first, breach the threshold without a
// break since the start of the condition's duration.
func (c *alertCondition) violated(points []driver.GCPPoint, now time.Time) bool {
	last := now

	for i := range points {
		p := &points[i]
		if !c.breaches(numberOf(&p.Value)) {
			return false
		}

		if c.missing == missingInactive && c.primary != nil && last.Sub(p.EndTime) > c.primary.AlignmentPeriod {
			return false
		}

		if now.Sub(p.EndTime) >= c.duration {
			return true
		}

		last = p.EndTime
	}

	return false
}

func groupID(s *driver.GCPTimeSeries) string {
	return (&seriesID{
		metricType: s.MetricType, metricLabels: s.MetricLabels, resourceType: s.ResourceType, resourceLabels: s.ResourceLabels,
	}).key()
}

// snoozed reports whether a snooze keeps the policy from opening incidents.
func (m *Mock) snoozed(policy string, now time.Time) bool {
	for _, r := range m.resources.All() {
		if r.Kind != driver.GCPSnoozes || !slices.Contains(strList(obj(r.Doc, "criteria"), "policies"), policy) {
			continue
		}

		iv := obj(r.Doc, "interval")
		start, startErr := time.Parse(timeLayout, str(iv, "startTime"))
		end, endErr := time.Parse(timeLayout, str(iv, "endTime"))

		if startErr == nil && endErr == nil && !now.Before(start) && now.Before(end) {
			return true
		}
	}

	return false
}
