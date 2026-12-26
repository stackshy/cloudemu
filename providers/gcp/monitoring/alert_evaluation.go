package monitoring

import (
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/monitoring/alarmeval"
	"github.com/stackshy/cloudemu/v2/internal/monitoring/metricstore"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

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

// watchLocked records which metrics an alarm reads, and the policy it follows,
// in place of what was recorded before. The caller holds alarmMu.
func (m *Mock) watchLocked(alarm *alarmData, policy *alertPolicy) {
	m.unwatchLocked(alarm.Name)

	// A policy without a condition to evaluate leaves its alarm on its own metric.
	if policy == nil || len(policy.conditions) == 0 {
		m.metrics.Watch(alarm.Name, []metricstore.Metric{{Namespace: alarm.Namespace, Name: alarm.MetricName}})

		return
	}

	m.policies[alarm.Name] = policy
	m.metrics.Watch(alarm.Name, policy.metrics())
}

func (m *Mock) unwatchLocked(name string) {
	if a, ok := m.alarms.Get(name); ok {
		m.metrics.Unwatch(name, []metricstore.Metric{{Namespace: a.Namespace, Name: a.MetricName}})
	}

	if p := m.policies[name]; p != nil {
		m.metrics.Unwatch(name, p.metrics())
		delete(m.policies, name)
	}
}

// restorePoliciesLocked reads the policies of restored alarms.
func (m *Mock) restorePoliciesLocked() {
	policies := map[string]*alertPolicy{}

	for name, r := range m.resources.All() {
		if r.Kind == driver.GCPAlertPolicies {
			policies[lastSegment(name)] = readPolicy(r.Doc)
		}
	}

	for name, a := range m.alarms.All() {
		m.watchLocked(a, policies[name])
	}
}

// updatePolicyAlarm makes the alarm of a policy follow its changed document. The
// state and the incidents stay until the next evaluation.
func (m *Mock) updatePolicyAlarm(doc map[string]any) {
	policy := readPolicy(doc)
	cfg := policy.alarmConfig(doc)

	m.alarmMu.Lock()
	defer m.alarmMu.Unlock()

	a, ok := m.alarms.Get(cfg.Name)
	if !ok {
		return
	}

	next := a.Clone()
	next.Namespace, next.MetricName, next.AlarmActions = cfg.Namespace, cfg.MetricName, cfg.AlarmActions
	next.ComparisonOperator, next.Threshold = cfg.ComparisonOperator, cfg.Threshold

	m.watchLocked(next, policy)
	m.alarms.Set(next.Name, next)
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
		if paused || slices.ContainsFunc(before, func(o incident) bool { return v.isOf(&o) }) {
			continue
		}

		opened := incident{
			ID: idgen.GenerateID("incident-"), Condition: v.condition.name, ConditionName: v.condition.displayName,
			Series: v.series, Resource: v.resource, Metric: v.metric, StartedAt: now,
		}
		alarm.Incidents = append(alarm.Incidents, opened)
		fires = append(fires, policyFire(alarm, p, &opened, alarmeval.StateAlarm, now))
	}

	return append(fires, m.applyPolicyState(alarm, p, seen || len(before) > 0, len(before) == 0, now)...)
}

// applyPolicyState sets the state that follows from the open incidents. seen
// says whether any condition has data. A policy whose ALARM state was set by
// hand has no incident to close, so the change itself is what gets delivered.
func (m *Mock) applyPolicyState(alarm *alarmData, p *alertPolicy, seen, byHand bool, now time.Time) []*incidentFire {
	state := alarmeval.StateInsufficientData

	switch {
	case len(alarm.Incidents) > 0:
		state = alarmeval.StateAlarm
	case seen:
		state = alarmeval.StateOK
	}

	old := alarm.State
	fire := m.transitionLocked(alarm, state, p.reason(alarm.Incidents), now)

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

	for _, stored := range m.matchStored(project, c.clauses) {
		s := &driver.GCPTimeSeries{
			MetricType: stored.id.metricType, MetricLabels: stored.id.metricLabels,
			ResourceType: stored.id.resourceType, ResourceLabels: stored.id.resourceLabels,
		}

		for _, agg := range []*driver.GCPAggregation{c.primary, c.secondary} {
			if agg != nil && agg.CrossSeriesReducer != "" && agg.CrossSeriesReducer != reduceNone {
				s = groupOf(s, "", agg.GroupByFields)
			}
		}

		id := groupID(s)
		known := knownSeries{
			resource: strings.Trim(s.ResourceType+","+incidentResourceID(s.ResourceLabels), ","), metric: s.MetricType,
			newest: stored.Newest,
		}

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
