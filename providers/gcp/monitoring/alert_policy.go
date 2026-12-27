package monitoring

import (
	"context"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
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

	// policyMetric names the placeholder series of a policy's backing alarm.
	policyMetric = "metric"
)

func conditionKinds() []string {
	return []string{condThreshold, condAbsent, condLog, condMQL, condPromQL, condSQL}
}

// createPolicyAlarm registers the backing alarm that carries the policy's
// notification channels and incident state.
func (m *Mock) createPolicyAlarm(_ context.Context, id string, doc map[string]any) (*incidentFire, error) {
	return m.putAlarm(driver.AlarmConfig{
		Name:               id,
		Namespace:          "gcp",
		MetricName:         policyMetric,
		ComparisonOperator: "GreaterThanThreshold",
		Period:             int(time.Minute / time.Second),
		EvaluationPeriods:  1,
		Stat:               "Average",
		AlarmActions:       strList(doc, "notificationChannels"),
	})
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

	if err := checkAlertStrategy(obj(doc, "alertStrategy")); err != nil {
		return err
	}

	return m.checkPolicyChannelsLocked(parent, strList(doc, fieldChannels))
}

// checkAlertStrategy validates the durations of a policy's alert strategy.
func checkAlertStrategy(s map[string]any) error {
	const field = "alert_policy.alert_strategy"

	if err := checkDuration(field+".auto_close", str(s, "autoClose")); err != nil {
		return err
	}

	for _, c := range list(s, "notificationChannelStrategy") {
		strategy, _ := c.(map[string]any)
		if err := checkDuration(field+".notification_channel_strategy.renotify_interval", str(strategy, "renotifyInterval")); err != nil {
			return err
		}
	}

	return checkDuration(field+".notification_rate_limit.period", str(obj(s, "notificationRateLimit"), "period"))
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

	if cmp := str(c, "comparison"); cmp != "COMPARISON_GT" && cmp != "COMPARISON_LT" {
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
	clauses, err := parseFilter(str(c, fieldFilter))
	if err != nil {
		return err
	}

	for _, need := range []string{"metric.type", "resource.type"} {
		if !slices.ContainsFunc(clauses, func(cl clause) bool { return cl.key == need }) {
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

	d, ok := driver.ParseGCPDuration(s)
	if !ok {
		return 0, invalidField(field, "%q is not a duration in seconds with the suffix \"s\", such as \"60s\".", s)
	}

	return d, nil
}

// checkDuration validates the form of an optional duration.
func checkDuration(field, s string) error {
	_, err := parseDuration(field, s)

	return err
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
	if end.Before(now) {
		return cerrors.Newf(cerrors.FailedPrecondition, "Snooze %s has ended and can no longer be updated.", name)
	}

	if !reflect.DeepEqual(cur["criteria"], next["criteria"]) {
		return invalidField("snooze.criteria", "the criteria of a snooze cannot be updated.")
	}

	nextStart, _, err := snoozeInterval(next)
	if err != nil || nextStart.Equal(start) {
		return err
	}

	if start.Before(now) {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"Snooze %s has started, so its interval.start_time can no longer be updated.", name)
	}

	return m.checkSnoozeStart(next)
}
