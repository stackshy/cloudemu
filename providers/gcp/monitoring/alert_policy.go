package monitoring

import (
	"slices"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/monitoring/metricstore"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

const (
	maxConditions     = 6
	maxPolicyChannels = 16
	maxDocumentation  = 8192
	maxSnoozePolicies = 16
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

func (m *Mock) prepareAlertPolicyLocked(parent string, doc map[string]any) error {
	setDefault(doc, fieldEnabled, true)

	if str(doc, fieldDisplayName) == "" {
		return invalidField("alert_policy.display_name", "a display name is required.")
	}

	query, err := checkConditions(list(doc, "conditions"))
	if err != nil {
		return err
	}

	if err := checkCombiner(str(doc, "combiner"), query); err != nil {
		return err
	}

	if len(str(obj(doc, "documentation"), "content")) > maxDocumentation {
		return invalidField("alert_policy.documentation.content", "at most %d characters are allowed.", maxDocumentation)
	}

	return m.checkPolicyChannelsLocked(parent, strList(doc, fieldChannels))
}

// checkConditions validates a policy's conditions and reports whether it is a
// query or log policy.
func checkConditions(conds []any) (query bool, err error) {
	if len(conds) == 0 || len(conds) > maxConditions {
		return false, invalidField("alert_policy.conditions", "a policy needs between 1 and %d conditions.", maxConditions)
	}

	for i, c := range conds {
		cond, _ := c.(map[string]any)

		kind, err := checkCondition("alert_policy.conditions["+strconv.Itoa(i)+"]", cond)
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

// checkCondition validates one condition and returns its variant.
func checkCondition(field string, cond map[string]any) (string, error) {
	if str(cond, fieldDisplayName) == "" {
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
	body := obj(cond, kind)

	switch kind {
	case condThreshold:
		return kind, checkThreshold(field+".condition_threshold", body)
	case condAbsent:
		return kind, checkAbsence(field+".condition_absent", body)
	case condLog:
		return kind, requireString(field+".condition_matched_log.filter", str(body, fieldFilter))
	default:
		return kind, requireString(field+".query", str(body, "query"))
	}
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

	d, err := parseDuration(str(c, "duration"))
	if str(c, "duration") == "" || err != nil || d%time.Minute != 0 {
		return invalidField(field+".duration", "is required and must be a multiple of 60 seconds.")
	}

	return nil
}

func checkAbsence(field string, c map[string]any) error {
	if err := checkMetricCondition(field, c); err != nil {
		return err
	}

	d, err := parseDuration(str(c, "duration"))
	if err != nil || d < minAbsence || d%time.Minute != 0 {
		return invalidField(field+".duration", "must be at least 120 seconds and a multiple of 60 seconds.")
	}

	return nil
}

// checkMetricCondition validates the filter and aggregations shared by
// threshold and absence conditions.
func checkMetricCondition(field string, c map[string]any) error {
	clauses, err := parseFilter(str(c, fieldFilter))
	if err != nil {
		return err
	}

	for _, need := range []string{"metric.type", "resource.type"} {
		if !slices.ContainsFunc(clauses, func(cl clause) bool { return cl.key == need }) {
			return invalidField(field+".filter", "must specify a restriction on %q.", need)
		}
	}

	for _, a := range list(c, "aggregations") {
		agg, _ := a.(map[string]any)
		if al := str(agg, "perSeriesAligner"); al == "" || al == alignNone {
			continue
		}

		d, err := parseDuration(str(agg, "alignmentPeriod"))
		if err != nil || d < minAlignment || d > maxAlignment {
			return invalidField(field+".aggregations.alignment_period", "must be between 60s and 90000s.")
		}
	}

	return nil
}

// parseDuration reads a proto3 JSON duration. An empty value is zero.
func parseDuration(s string) (time.Duration, error) {
	if s == "" {
		return 0, nil
	}

	return time.ParseDuration(s)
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

	iv := obj(doc, "interval")
	start, startErr := time.Parse(timeLayout, str(iv, "startTime"))
	end, endErr := time.Parse(timeLayout, str(iv, "endTime"))

	if startErr != nil || endErr != nil || end.Before(start) {
		return invalidField("snooze.interval", "start_time and end_time are required, with end_time not before start_time.")
	}

	return nil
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
	clauses           []clause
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

	if d, err := parseDuration(str(obj(doc, "alertStrategy"), "autoClose")); err == nil && d > 0 {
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

	clauses, err := parseFilter(str(body, fieldFilter))
	if err != nil || checkSeriesClauses(clauses) != nil {
		return c, false
	}

	c.name, c.displayName, c.clauses = str(cond, fieldName), str(cond, fieldDisplayName), clauses
	c.less = str(body, "comparison") == comparisonLess
	c.threshold, _ = num(body, "thresholdValue")
	c.missing = str(body, "evaluationMissingData")
	c.duration, err = parseDuration(str(body, "duration"))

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
	period, _ := parseDuration(str(agg, "alignmentPeriod"))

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
		types := exactTypes(p.conditions[i].clauses)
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

	if types := exactTypes(c.clauses); len(types) == 1 {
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
