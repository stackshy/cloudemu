package monitoring

import (
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/monitoring/metricstore"
	"github.com/stackshy/cloudemu/v2/internal/monitoring/protoduration"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

const (
	maxConditions     = 6
	maxPolicyChannels = 16
	maxDocumentation  = 8192
	maxSnoozePolicies = 16
	snoozeClockSkew   = 15 * time.Second
	minAbsence        = 2 * time.Minute
	minAlignment      = time.Minute
	maxAlignment      = 25 * time.Hour
	timeLayout        = time.RFC3339Nano

	condThreshold = "conditionThreshold"
	condAbsent    = "conditionAbsent"
	condLog       = "conditionMatchedLog"
	condMQL       = "conditionMonitoringQueryLanguage"
	condPromQL    = "conditionPrometheusQueryLanguage"
	condSQL       = "conditionSql"

	combineUnspecified = "COMBINE_UNSPECIFIED"

	// policyMetric names the metric of a policy's alarm when the policy has no
	// single one.
	policyMetric = "metric"
)

func conditionKinds() []string {
	return []string{condThreshold, condAbsent, condLog, condMQL, condPromQL, condSQL}
}

// prepareAlertPolicyLocked validates doc and fills its defaults. stored is the
// policy doc replaces, or nil on create. Conditions and durations it already
// holds are not checked again, so a policy restored from an older snapshot can
// still be updated.
func (m *Mock) prepareAlertPolicyLocked(parent string, doc, stored map[string]any) error {
	setDefault(doc, fieldEnabled, true)

	if str(doc, fieldDisplayName) == "" {
		return invalidField("alert_policy.display_name", "a display name is required.")
	}

	query, err := checkConditions(list(doc, "conditions"), list(stored, "conditions"))
	if err != nil {
		return err
	}

	if err := checkCombiner(str(doc, "combiner"), query); err != nil {
		return err
	}

	if len(str(obj(doc, "documentation"), "content")) > maxDocumentation {
		return invalidField("alert_policy.documentation.content", "at most %d characters are allowed.", maxDocumentation)
	}

	if err := checkAlertStrategy(obj(doc, "alertStrategy"), obj(stored, "alertStrategy")); err != nil {
		return err
	}

	return m.checkPolicyChannelsLocked(parent, strList(doc, fieldChannels))
}

// checkAlertStrategy validates the durations of a policy's alert strategy that
// differ from the stored ones.
func checkAlertStrategy(s, stored map[string]any) error {
	const field = "alert_policy.alert_strategy"

	if v := str(s, "autoClose"); v != str(stored, "autoClose") {
		if err := checkDuration(field+".auto_close", v); err != nil {
			return err
		}
	}

	for _, c := range list(s, "notificationChannelStrategy") {
		if isStored(c, list(stored, "notificationChannelStrategy")) {
			continue
		}

		strategy, _ := c.(map[string]any)
		if err := checkDuration(field+".notification_channel_strategy.renotify_interval", str(strategy, "renotifyInterval")); err != nil {
			return err
		}
	}

	period := str(obj(s, "notificationRateLimit"), "period")
	if period == str(obj(stored, "notificationRateLimit"), "period") {
		return nil
	}

	return checkDuration(field+".notification_rate_limit.period", period)
}

// isStored reports whether v is one of the stored entries, unchanged.
func isStored(v any, stored []any) bool {
	return slices.ContainsFunc(stored, func(s any) bool { return reflect.DeepEqual(s, v) })
}

// checkConditions validates a policy's conditions and reports whether it is a
// query or log policy.
func checkConditions(conds, stored []any) (query bool, err error) {
	if len(conds) == 0 || len(conds) > maxConditions {
		return false, invalidField("alert_policy.conditions", "a policy needs between 1 and %d conditions.", maxConditions)
	}

	for i, c := range conds {
		cond, _ := c.(map[string]any)

		kind, err := conditionKind("alert_policy.conditions["+strconv.Itoa(i)+"]", cond, isStored(c, stored))
		if err != nil {
			return false, err
		}

		query = query || (kind != condThreshold && kind != condAbsent)
	}

	if query && len(conds) > 1 {
		return false, invalidField("alert_policy.conditions", "a query or log condition must be the only condition.")
	}

	return query, nil
}

func checkCombiner(combiner string, query bool) error {
	switch combiner {
	case "AND", "OR", "AND_WITH_MATCHING_RESOURCE":
		return nil
	case "", combineUnspecified:
		if query {
			return nil
		}

		return invalidField("alert_policy.combiner", "a combiner must be specified.")
	default:
		return invalidField("alert_policy.combiner", "unknown combiner %q.", combiner)
	}
}

func (m *Mock) checkPolicyChannelsLocked(parent string, channels []string) error {
	if len(channels) > maxPolicyChannels {
		return invalidField("alert_policy.notification_channels", "at most %d channels are allowed.", maxPolicyChannels)
	}

	for _, ref := range channels {
		prefix := parent + "/" + driver.GCPNotificationChannels + "/"
		if _, ok := m.channels.Get(lastSegment(ref)); !ok || !strings.HasPrefix(ref, prefix) {
			return cerrors.Newf(cerrors.NotFound, "Notification channel %s does not exist.", ref)
		}
	}

	return nil
}

// conditionKind returns the variant of one condition, and validates the
// condition unless it is already stored.
func conditionKind(field string, cond map[string]any, stored bool) (string, error) {
	if !stored && str(cond, fieldDisplayName) == "" {
		return "", invalidField(field+".display_name", "a display name is required.")
	}

	var found []string

	for _, k := range conditionKinds() {
		if obj(cond, k) != nil {
			found = append(found, k)
		}
	}

	if len(found) != 1 {
		return "", invalidField(field, "exactly one condition type must be set.")
	}

	kind := found[0]
	if stored {
		return kind, nil
	}

	body := obj(cond, kind)

	switch kind {
	case condThreshold:
		return kind, checkThreshold(field+".condition_threshold", body)
	case condAbsent:
		return kind, checkAbsence(field+".condition_absent", body)
	case condLog:
		return kind, requireString(field+".condition_matched_log.filter", str(body, fieldFilter))
	default:
		return kind, checkQuery(field, body)
	}
}

// checkQuery validates a condition written in a query language.
func checkQuery(field string, c map[string]any) error {
	if err := requireString(field+".query", str(c, "query")); err != nil {
		return err
	}

	d, err := parseDuration(field+".duration", str(c, "duration"))
	if err != nil {
		return err
	}

	if d < 0 {
		return invalidField(field+".duration", "must not be negative.")
	}

	return checkDuration(field+".evaluation_interval", str(c, "evaluationInterval"))
}

func requireString(field, v string) error {
	if v == "" {
		return invalidField(field, "a value is required.")
	}

	return nil
}

func checkThreshold(field string, c map[string]any) error {
	if err := checkMetricCondition(field, c); err != nil {
		return err
	}

	if cmp := str(c, "comparison"); cmp != "COMPARISON_GT" && cmp != comparisonLess {
		return invalidField(field+".comparison", "only COMPARISON_GT and COMPARISON_LT are supported.")
	}

	d, err := parseDuration(field+".duration", str(c, "duration"))
	if err != nil {
		return err
	}

	if str(c, "duration") == "" || d < 0 || d%time.Minute != 0 {
		return invalidField(field+".duration", "is required and must be zero or a positive multiple of 60 seconds.")
	}

	return checkDuration(field+".forecast_options.forecast_horizon", str(obj(c, "forecastOptions"), "forecastHorizon"))
}

func checkAbsence(field string, c map[string]any) error {
	if err := checkMetricCondition(field, c); err != nil {
		return err
	}

	d, err := parseDuration(field+".duration", str(c, "duration"))
	if err != nil {
		return err
	}

	if d < minAbsence || d%time.Minute != 0 {
		return invalidField(field+".duration", "must be at least 120 seconds and a multiple of 60 seconds.")
	}

	return nil
}

// checkMetricCondition validates the filter and aggregations shared by
// threshold and absence conditions.
func checkMetricCondition(field string, c map[string]any) error {
	filter, err := parseFilter(str(c, fieldFilter))
	if err != nil {
		return err
	}

	for _, need := range []string{keyMetricType, keyResourceType} {
		if !filter.restricts(need) {
			return invalidField(field+".filter", "must specify a restriction on %q.", need)
		}
	}

	if err := checkAlignments(field+".aggregations", list(c, "aggregations")); err != nil {
		return err
	}

	return checkAlignments(field+".denominator_aggregations", list(c, "denominatorAggregations"))
}

// checkAlignments validates the alignment periods of a condition's
// aggregations. The range only matters to an aggregation that aligns.
func checkAlignments(field string, aggs []any) error {
	for _, a := range aggs {
		agg, _ := a.(map[string]any)

		d, err := parseDuration(field+".alignment_period", str(agg, "alignmentPeriod"))
		if err != nil {
			return err
		}

		if al := str(agg, "perSeriesAligner"); al == "" || al == alignNone {
			continue
		}

		if d < minAlignment || d > maxAlignment {
			return invalidField(field+".alignment_period", "must be between 60s and 90000s.")
		}
	}

	return nil
}

// parseDuration reads the proto3 JSON duration in field. An empty value is zero.
func parseDuration(field, s string) (time.Duration, error) {
	if s == "" {
		return 0, nil
	}

	d, ok := protoduration.Parse(s)
	if !ok {
		return 0, invalidField(field, "%q is not a duration in seconds with the suffix \"s\", such as \"60s\".", s)
	}

	return d, nil
}

// parseStoredDuration reads a duration from a stored alert policy. Earlier
// builds accepted Go duration syntax such as "1m" and "1h", so fall back to
// time.ParseDuration to keep restored policies working.
func parseStoredDuration(s string) (time.Duration, error) {
	if s == "" {
		return 0, nil
	}

	if d, ok := protoduration.Parse(s); ok {
		return d, nil
	}

	return time.ParseDuration(s)
}

// checkDuration validates an optional non-negative duration.
func checkDuration(field, s string) error {
	d, err := parseDuration(field, s)
	if err != nil {
		return err
	}

	if d < 0 {
		return invalidField(field, "must not be negative.")
	}

	return nil
}

// nameConditions gives every unnamed condition its resource name.
func nameConditions(doc map[string]any) {
	for _, c := range list(doc, "conditions") {
		cond, ok := c.(map[string]any)
		if !ok || str(cond, fieldName) != "" {
			continue
		}

		id, _ := nextID()
		cond[fieldName] = str(doc, fieldName) + "/conditions/" + id
	}
}

func (m *Mock) prepareSnoozeLocked(doc map[string]any) error {
	if str(doc, fieldDisplayName) == "" {
		return invalidField("snooze.display_name", "a display name is required.")
	}

	policies := strList(obj(doc, "criteria"), "policies")
	if len(policies) == 0 || len(policies) > maxSnoozePolicies {
		return invalidField("snooze.criteria.policies", "between 1 and %d policies are required.", maxSnoozePolicies)
	}

	for _, p := range policies {
		if _, ok := m.lookupLocked(driver.GCPAlertPolicies, p); !ok {
			return notFound("AlertPolicy", p)
		}
	}

	_, _, err := snoozeInterval(doc)

	return err
}

func snoozeInterval(doc map[string]any) (start, end time.Time, err error) {
	iv := obj(doc, "interval")
	start, startErr := time.Parse(timeLayout, str(iv, "startTime"))
	end, endErr := time.Parse(timeLayout, str(iv, "endTime"))

	if startErr != nil || endErr != nil || end.Before(start) {
		return start, end, invalidField("snooze.interval",
			"start_time and end_time are required, with end_time not before start_time.")
	}

	return start, end, nil
}

// checkSnoozeStart refuses a new start time in the past, allowing for the time a
// request takes to arrive.
func (m *Mock) checkSnoozeStart(doc map[string]any) error {
	start, _, err := snoozeInterval(doc)
	if err != nil {
		return err
	}

	if start.Before(m.opts.Clock.Now().Add(-snoozeClockSkew)) {
		return invalidField("snooze.interval.start_time", "%s is in the past.", start.Format(timeLayout))
	}

	return nil
}

// checkSnoozeUpdate applies the update rules of a snooze: its criteria are
// fixed, its start time is fixed once it has started, and nothing can change
// after its end. A request without a mask replaces the whole snooze, which is
// how gcloud cancels one, so what counts is what differs.
func (m *Mock) checkSnoozeUpdate(name string, cur, next map[string]any, mask []string) error {
	for _, path := range mask {
		if !slices.Contains([]string{fieldDisplayName, "interval.startTime", "interval.endTime"}, camelCase(path)) {
			return invalidField("update_mask",
				"%q cannot be updated. Only display_name, interval.start_time and interval.end_time can.", path)
		}
	}

	start, end, err := snoozeInterval(cur)
	if err != nil {
		return err
	}

	now := m.opts.Clock.Now()
	if !end.After(now) {
		return cerrors.Newf(cerrors.FailedPrecondition, "Snooze %s has ended and can no longer be updated.", name)
	}

	if !reflect.DeepEqual(cur["criteria"], next["criteria"]) {
		return invalidField("snooze.criteria", "the criteria of a snooze cannot be updated.")
	}

	nextStart, _, err := snoozeInterval(next)
	// gcloud sends the old start back cut to milliseconds.
	if err != nil || nextStart.Truncate(time.Millisecond).Equal(start.Truncate(time.Millisecond)) {
		return err
	}

	if !start.After(now) {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"Snooze %s has started, so its interval.start_time can no longer be updated.", name)
	}

	return m.checkSnoozeStart(next)
}

const (
	comparisonLess = "COMPARISON_LT"

	missingActive   = "EVALUATION_MISSING_DATA_ACTIVE"
	missingInactive = "EVALUATION_MISSING_DATA_INACTIVE"

	combineOr           = "OR"
	combineSameResource = "AND_WITH_MATCHING_RESOURCE"

	// defaultAutoClose is alertStrategy.autoClose when a policy has none.
	defaultAutoClose = 7 * 24 * time.Hour
	fullPercent      = 100
)

// alertPolicy is what an evaluation needs of a stored alert policy.
type alertPolicy struct {
	name, displayName string
	enabled           bool
	combiner          string
	autoClose         time.Duration
	conditions        []alertCondition
}

// alertCondition is a threshold or absence condition.
type alertCondition struct {
	name, displayName string
	filter            *filterExpr
	primary           *driver.GCPAggregation
	secondary         *driver.GCPAggregation
	absent            bool
	less              bool
	threshold         float64
	duration          time.Duration
	missing           string
	triggerCount      int
	triggerPercent    float64
}

// readPolicy reads the conditions of a policy document that prepareLocked
// accepted. Conditions on logs, queries, ratios and forecasts are not
// evaluated, and neither is a policy that combines one with AND.
func readPolicy(doc map[string]any) *alertPolicy {
	enabled, _ := doc[fieldEnabled].(bool)
	p := &alertPolicy{
		name: str(doc, fieldName), displayName: str(doc, fieldDisplayName), enabled: enabled,
		combiner: str(doc, "combiner"), autoClose: defaultAutoClose,
	}

	if d, err := parseStoredDuration(str(obj(doc, "alertStrategy"), "autoClose")); err == nil && d > 0 {
		p.autoClose = d
	}

	conds := list(doc, "conditions")

	for _, v := range conds {
		cond, _ := v.(map[string]any)
		if c, ok := readCondition(cond); ok {
			p.conditions = append(p.conditions, c)
		}
	}

	if p.combiner != combineOr && len(p.conditions) < len(conds) {
		p.conditions = nil
	}

	return p
}

func readCondition(cond map[string]any) (c alertCondition, ok bool) {
	body := obj(cond, condThreshold)
	if body == nil {
		body = obj(cond, condAbsent)
		c.absent = true
	}

	if body == nil || str(body, "denominatorFilter") != "" || obj(body, "forecastOptions") != nil {
		return c, false
	}

	filter, err := parseStoredFilter(str(body, fieldFilter))
	if err != nil || checkSeriesFilter(filter) != nil {
		return c, false
	}

	c.name, c.displayName, c.filter = str(cond, fieldName), str(cond, fieldDisplayName), filter
	c.less = str(body, "comparison") == comparisonLess
	c.threshold, _ = num(body, "thresholdValue")
	c.missing = str(body, "evaluationMissingData")
	c.duration, err = parseStoredDuration(str(body, "duration"))

	trigger := obj(body, "trigger")
	count, _ := num(trigger, "count")
	c.triggerCount = max(int(count), 1)
	c.triggerPercent, _ = num(trigger, "percent")

	aggs := list(body, "aggregations")
	c.primary, c.secondary = readAggregation(aggs, 0), readAggregation(aggs, 1)

	return c, err == nil
}

// readAggregation reads aggregation i of a condition, or nil when it does not
// align the series.
func readAggregation(aggs []any, i int) *driver.GCPAggregation {
	if i >= len(aggs) {
		return nil
	}

	agg, _ := aggs[i].(map[string]any)
	period, _ := parseStoredDuration(str(agg, "alignmentPeriod"))

	if al := str(agg, "perSeriesAligner"); al == "" || al == alignNone {
		return nil
	}

	return &driver.GCPAggregation{
		AlignmentPeriod: period, PerSeriesAligner: str(agg, "perSeriesAligner"),
		CrossSeriesReducer: str(agg, "crossSeriesReducer"), GroupByFields: strList(agg, "groupByFields"),
	}
}

func (c *alertCondition) breaches(v float64) bool {
	if c.less {
		return v < c.threshold
	}

	return v > c.threshold
}

// triggered reports whether enough of the series violate the condition.
func (c *alertCondition) triggered(violating, series int) bool {
	if c.triggerPercent > 0 {
		return violating > 0 && float64(violating)*fullPercent >= c.triggerPercent*float64(series)
	}

	return violating >= c.triggerCount
}

// metrics lists the metrics the conditions read. The empty metric stands for a
// condition that does not name its metrics in full.
func (p *alertPolicy) metrics() []metricstore.Metric {
	var out []metricstore.Metric

	for i := range p.conditions {
		types := exactTypes(p.conditions[i].filter)
		if types == nil {
			out = append(out, metricstore.Metric{})
		}

		for _, t := range types {
			ns, name := splitMetricType(t)
			out = append(out, metricstore.Metric{Namespace: ns, Name: name})
		}
	}

	return out
}

// alarmConfig is the alarm that carries the state of a policy. It shows the
// first condition the policy evaluates.
func (p *alertPolicy) alarmConfig(doc map[string]any) driver.AlarmConfig {
	cfg := driver.AlarmConfig{
		Name:               lastSegment(p.name),
		Namespace:          "gcp",
		MetricName:         policyMetric,
		ComparisonOperator: "GreaterThanThreshold",
		Period:             minPeriodSeconds,
		EvaluationPeriods:  1,
		Stat:               statAverage,
		AlarmActions:       strList(doc, fieldChannels),
	}

	if len(p.conditions) == 0 {
		return cfg
	}

	c := &p.conditions[0]
	cfg.Threshold = c.threshold

	if c.less {
		cfg.ComparisonOperator = "LessThanThreshold"
	}

	if types := exactTypes(c.filter); len(types) == 1 {
		cfg.Namespace, cfg.MetricName = splitMetricType(types[0])
	}

	return cfg
}

// incidentsReason says why a policy has open incidents.
func incidentsReason(open []incident) string {
	if len(open) == 0 {
		return "No condition is met."
	}

	series := 0

	for i := range open {
		if open[i].Condition == open[0].Condition {
			series++
		}
	}

	return "Condition " + strconv.Quote(open[0].ConditionName) + " is met by " + strconv.Itoa(series) + " time series."
}

// combine returns the violations that open incidents: those of every condition
// that is met, or none while the combiner is not satisfied.
func (p *alertPolicy) combine(met [][]violation) []violation {
	all := slices.Concat(met...)

	if p.combiner == combineOr || len(met) < 2 {
		return all
	}

	if slices.ContainsFunc(met, func(v []violation) bool { return len(v) == 0 }) {
		return nil
	}

	if p.combiner != combineSameResource {
		return all
	}

	return slices.DeleteFunc(all, func(v violation) bool {
		return slices.ContainsFunc(met, func(of []violation) bool {
			return !slices.ContainsFunc(of, func(o violation) bool { return o.resource == v.resource })
		})
	})
}
