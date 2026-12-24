package monitoring

import (
	"context"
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

	if cmp := str(c, "comparison"); cmp != "COMPARISON_GT" && cmp != "COMPARISON_LT" {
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
