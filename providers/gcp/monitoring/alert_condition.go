package monitoring

import (
	"slices"
	"strconv"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/monitoring/metricstore"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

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
		Stat:               "Average",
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

// reason says why a policy has open incidents.
func (p *alertPolicy) reason(open []incident) string {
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
