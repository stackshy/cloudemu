package cloudwatch

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/stackshy/cloudemu/v2/internal/monitoring/alarmeval"
	"github.com/stackshy/cloudemu/v2/internal/monitoring/metricmath"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// validateAlarm applies the PutMetricAlarm rules.
func validateAlarm(cfg *driver.AlarmConfig) error {
	if !comparisonOperatorValid(cfg.ComparisonOperator) {
		return refuse(reasonValidation, "Invalid ComparisonOperator: "+cfg.ComparisonOperator)
	}

	if cfg.Unit != "" && !alarmeval.ValidUnit(cfg.Unit) {
		return refuse(reasonValidation, "1 validation error detected: Value '"+cfg.Unit+
			"' at 'unit' failed to satisfy constraint: Member must satisfy enum value set: ["+
			strings.Join(alarmeval.Units(), ", ")+"]")
	}

	for _, check := range []func(*driver.AlarmConfig) error{
		validateAlarmMetrics, validateAnomalyThreshold, validateAlarmStatistic, validateAlarmPeriods, validateLowSample, validateWindow,
	} {
		if err := check(cfg); err != nil {
			return err
		}
	}

	return nil
}

// validComparisonOperators is the closed CloudWatch ComparisonOperator enum.
// AWS rejects any other value with a ValidationError. Storing it would leave
// the alarm unable to fire.
//
//nolint:gochecknoglobals // fixed lookup table for a closed enum.
var validComparisonOperators = map[string]bool{
	"GreaterThanOrEqualToThreshold":            true,
	"GreaterThanThreshold":                     true,
	"LessThanThreshold":                        true,
	"LessThanOrEqualToThreshold":               true,
	"LessThanLowerOrGreaterThanUpperThreshold": true,
	"LessThanLowerThreshold":                   true,
	"GreaterThanUpperThreshold":                true,
}

// comparisonOperatorValid reports whether op is empty or in the enum. Metric
// math and anomaly alarms may leave it out.
func comparisonOperatorValid(op string) bool {
	return op == "" || validComparisonOperators[op]
}

// validateAnomalyThreshold checks the band operators. They compare against
// the ANOMALY_DETECTION_BAND entry named by ThresholdMetricId, and only they
// can use it.
func validateAnomalyThreshold(cfg *driver.AlarmConfig) error {
	band := alarmeval.IsBandOperator(cfg.ComparisonOperator)

	switch {
	case band && cfg.ThresholdMetricID == "":
		return refuse(reasonValidation, "ComparisonOperator "+cfg.ComparisonOperator+
			" can only be used with ThresholdMetricId.")
	case cfg.ThresholdMetricID == "":
		return nil
	case !band:
		return refuse(reasonValidation, "ThresholdMetricId can only be used with the LessThanLowerOrGreaterThanUpperThreshold, "+
			"LessThanLowerThreshold or GreaterThanUpperThreshold comparison operators.")
	case cfg.ThresholdSet || cfg.Threshold != 0:
		return refuse(reasonValidation, "Threshold cannot be used with ThresholdMetricId.")
	}

	for i := range cfg.Metrics {
		if cfg.Metrics[i].ID != cfg.ThresholdMetricID {
			continue
		}

		if _, ok := metricmath.BandInput(cfg.Metrics[i].Expression); !ok {
			return refuse(reasonValidation, "ThresholdMetricId "+cfg.ThresholdMetricID+
				" must name an ANOMALY_DETECTION_BAND expression.")
		}
	}

	return nil
}

// metricQueryIDPattern is the MetricDataQuery Id rule from the API reference.
var metricQueryIDPattern = regexp.MustCompile(`^[a-z][a-zA-Z0-9_]*$`)

// validateAlarmMetrics checks the Metrics list of a metric-math alarm. An
// expression outside the supported syntax is stored as is, because AWS accepts
// it. It evaluates to no data.
func validateAlarmMetrics(cfg *driver.AlarmConfig) error {
	if len(cfg.Metrics) == 0 {
		return validateSingleMetric(cfg)
	}

	if hasSingleMetricFields(cfg) {
		return refuse(reasonValidation, "Metrics cannot be used with MetricName, Namespace, Dimensions, Period, Unit, "+
			"Statistic or ExtendedStatistic.")
	}

	if err := validateQueryCounts(cfg.Metrics); err != nil {
		return err
	}

	ids, err := metricQueryIDs(cfg.Metrics)
	if err != nil {
		return err
	}

	return validateQueryLinks(cfg, ids)
}

// validateQueryLinks checks how the entries refer to each other: one watched
// entry, a known ThresholdMetricId, known references and no cycle.
func validateQueryLinks(cfg *driver.AlarmConfig, ids map[string]bool) error {
	if len(metricmath.Watched(cfg.Metrics, cfg.ThresholdMetricID)) != 1 {
		return refuse(reasonValidation, "Exactly one element of the metrics list should return data.")
	}

	if cfg.ThresholdMetricID != "" && !ids[cfg.ThresholdMetricID] {
		return refuse(reasonValidation, "ThresholdMetricId "+cfg.ThresholdMetricID+" does not match any Id in the metrics list.")
	}

	if err := expressionRefsKnown(cfg.Metrics, ids); err != nil {
		return err
	}

	if id, ok := metricmath.Cycle(cfg.Metrics); ok {
		return refuse(reasonValidation, "Error in expression '"+id+"': Circular dependency in the metrics list.")
	}

	if err := metricmath.Validate(cfg.Metrics, metricmath.ValidateOptions{Alarm: true, ThresholdID: cfg.ThresholdMetricID}); err != nil {
		return refuse(reasonValidation, err.Error())
	}

	return nil
}

// validateSingleMetric checks an alarm without Metrics. It must name a
// metric and cannot use ThresholdMetricId.
func validateSingleMetric(cfg *driver.AlarmConfig) error {
	if cfg.ThresholdMetricID != "" {
		return refuse(reasonValidation, "ThresholdMetricId can only be used with Metrics.")
	}

	if cfg.MetricName == "" {
		return refuse(reasonValidation, "For each PutMetricAlarm operation, you must specify either MetricName, "+
			"a Metrics array, or an EvaluationCriteria.")
	}

	return nil
}

// hasSingleMetricFields reports whether any field of a single-metric alarm
// is set. Metrics replaces all of them.
func hasSingleMetricFields(cfg *driver.AlarmConfig) bool {
	return cfg.Namespace != "" || cfg.MetricName != "" || len(cfg.Dimensions) > 0 || cfg.Period != 0 ||
		cfg.Unit != "" || cfg.Stat != "" || cfg.ExtendedStatistic != ""
}

// metricQueryIDs checks each entry's Id and shape and returns the set of Ids.
func metricQueryIDs(queries []driver.MetricDataQuery) (map[string]bool, error) {
	ids := make(map[string]bool, len(queries))

	for i := range queries {
		q := &queries[i]

		if !metricQueryIDPattern.MatchString(q.ID) {
			return nil, refuse(reasonValidation, "Invalid metrics list: the id '"+q.ID+
				"' must start with a lowercase letter and contain only letters, numbers and underscores.")
		}

		if ids[q.ID] {
			return nil, refuse(reasonValidation, "Invalid metrics list: the id '"+q.ID+"' is used more than once.")
		}

		ids[q.ID] = true

		if err := validateQueryShape(q); err != nil {
			return nil, err
		}
	}

	return ids, nil
}

// Limits on a PutMetricAlarm Metrics list.
const (
	maxAlarmMetricStats  = 10
	maxAlarmExpressions  = 10
	secondsPerMinute     = 60
	highResolutionPeriod = 30
	highResolutionStep   = 10
)

// validAlarmPeriod reports whether p is 10, 20, 30 or a multiple of 60.
func validAlarmPeriod(p int) bool {
	if p <= 0 {
		return false
	}

	if p <= highResolutionPeriod {
		return p%highResolutionStep == 0
	}

	return p%secondsPerMinute == 0
}

// validateQueryShape checks one Metrics entry. It has exactly one of
// MetricStat and Expression. A MetricStat needs a valid Period and a Stat.
// An Expression Period, when set, follows the same Period rule.
func validateQueryShape(q *driver.MetricDataQuery) error {
	if (q.MetricStat == nil) == (q.Expression == "") {
		return refuse(reasonValidation, "Invalid metrics list: the element '"+q.ID+
			"' must specify exactly one of MetricStat and Expression.")
	}

	if ms := q.MetricStat; ms != nil {
		if !validAlarmPeriod(ms.Period) {
			return refuse(reasonValidation, "Invalid metrics list: the element '"+q.ID+
				"' must have a MetricStat Period of 10, 20, 30 or a multiple of 60.")
		}

		if ms.Stat == "" {
			return refuse(reasonValidation, "Invalid metrics list: the element '"+q.ID+"' must have a MetricStat Stat.")
		}
	}

	if q.Period != 0 && !validAlarmPeriod(q.Period) {
		return refuse(reasonValidation, "Invalid metrics list: the element '"+q.ID+
			"' must have a Period of 10, 20, 30 or a multiple of 60.")
	}

	return nil
}

// validateQueryCounts enforces the per-alarm limits on MetricStat and
// Expression entries.
func validateQueryCounts(queries []driver.MetricDataQuery) error {
	stats, exprs := 0, 0

	for i := range queries {
		if queries[i].MetricStat != nil {
			stats++
		} else {
			exprs++
		}
	}

	if stats > maxAlarmMetricStats {
		return refuse(reasonValidation, "The metrics list can contain at most 10 MetricStat elements.")
	}

	if exprs > maxAlarmExpressions {
		return refuse(reasonValidation, "The metrics list can contain at most 10 Expression elements.")
	}

	return nil
}

// expressionRefsKnown checks that each expression only reads Ids in the list.
func expressionRefsKnown(queries []driver.MetricDataQuery, ids map[string]bool) error {
	for i := range queries {
		refs, ok := metricmath.References(queries[i].Expression)
		if !ok {
			continue
		}

		for _, ref := range refs {
			if !ids[ref] {
				return refuse(reasonValidation, "Error in expression '"+queries[i].ID+"': Unrecognized metric '"+ref+"'.")
			}
		}
	}

	return nil
}

// lowSampleEvaluate is the default EvaluateLowSampleCountPercentile value.
const lowSampleEvaluate = "evaluate"

// validateAlarmStatistic applies the PutMetricAlarm rule for an alarm on
// MetricName: "you must specify either Statistic or ExtendedStatistic but not
// both". ExtendedStatistic must follow the extended statistic grammar.
func validateAlarmStatistic(cfg *driver.AlarmConfig) error {
	if len(cfg.Metrics) > 0 || cfg.MetricName == "" {
		return nil
	}

	switch {
	case cfg.Stat != "" && cfg.ExtendedStatistic != "":
		return refuse(reasonParameterCombination, "Exactly one of Statistic or ExtendedStatistic must be specified.")
	case cfg.Stat == "" && cfg.ExtendedStatistic == "":
		return refuse(reasonValidation, "Exactly one of Statistic or ExtendedStatistic must be specified.")
	case cfg.Stat != "" && !validStatistics[cfg.Stat]:
		return refuse(reasonValidation, "1 validation error detected: Value '"+cfg.Stat+
			"' at 'statistic' failed to satisfy constraint: Member must satisfy enum value set: "+
			"[Maximum, SampleCount, Sum, Minimum, Average]")
	case cfg.ExtendedStatistic != "":
		return validateExtendedStatistic(cfg.ExtendedStatistic)
	}

	return nil
}

func validateExtendedStatistic(stat string) error {
	if _, err := alarmeval.ParseExtendedStatistic(stat); err != nil {
		return refuse(reasonValidation, "The value "+stat+" for parameter ExtendedStatistic is not supported.")
	}

	return nil
}

// validStatistics is the closed Statistic enum.
//
//nolint:gochecknoglobals // fixed lookup table for a closed enum.
var validStatistics = map[string]bool{
	statSampleCount: true, "Average": true, statSum: true, statMinimum: true, statMaximum: true,
}

// How far back, in seconds, EvaluationPeriods * Period may reach: one day
// for a Period under an hour, seven days for a Period of an hour or more.
const (
	maxAlarmLookbackDay  = 86400
	maxAlarmLookbackWeek = 604800
	hourPeriod           = 3600
	defaultAlarmPeriod   = 60
)

// validateAlarmPeriods checks Period and DatapointsToAlarm. A single-metric
// alarm's Period is 10, 20, 30 or a multiple of 60, and EvaluationPeriods *
// Period is capped at a day, or at a week when Period is an hour or more.
func validateAlarmPeriods(cfg *driver.AlarmConfig) error {
	if cfg.DatapointsToAlarm > 0 && cfg.EvaluationPeriods > 0 && cfg.DatapointsToAlarm > cfg.EvaluationPeriods {
		return refuse(reasonValidation, "DatapointsToAlarm must be less than or equal to EvaluationPeriods.")
	}

	// validateQueryShape checks the MetricStat periods of a metric math
	// alarm. Each one is held to the same lookback cap.
	if len(cfg.Metrics) > 0 {
		for _, p := range alarmPeriods(cfg) {
			if err := validateAlarmLookback(p, cfg.EvaluationPeriods); err != nil {
				return err
			}
		}

		return nil
	}

	if cfg.Period != 0 && !validAlarmPeriod(cfg.Period) {
		return refuse(reasonValidation, "Period must be 10, 20, 30 or a multiple of 60")
	}

	return validateAlarmLookback(cfg.Period, cfg.EvaluationPeriods)
}

// validateAlarmLookback checks EvaluationPeriods * Period against the day or
// week cap that applies to period p. It divides instead of multiplying, so a
// huge Period or EvaluationPeriods cannot overflow past the cap. An alarm
// without a period is evaluated over periods of defaultAlarmPeriod.
func validateAlarmLookback(p, evaluationPeriods int) error {
	if p <= 0 {
		p = defaultAlarmPeriod
	}

	n := max(evaluationPeriods, 1)

	switch {
	case p < hourPeriod && n > maxAlarmLookbackDay/p:
		return refuse(reasonValidation, "Metrics cannot be checked across more than a day "+
			"(EvaluationPeriods * Period must be <= 86400)")
	case p >= hourPeriod && n > maxAlarmLookbackWeek/p:
		return refuse(reasonValidation, "Metrics cannot be checked across more than a week "+
			"(EvaluationPeriods * Period must be <= 604800)")
	}

	return nil
}

// validateLowSample checks EvaluateLowSampleCountPercentile.
func validateLowSample(cfg *driver.AlarmConfig) error {
	switch v := cfg.EvaluateLowSampleCountPercentile; v {
	case "", lowSampleEvaluate, lowSampleIgnore:
		return nil
	default:
		return refuse(reasonValidation, "1 validation error detected: Value '"+v+
			"' at 'evaluateLowSampleCountPercentile' failed to satisfy constraint: "+
			"Member must satisfy enum value set: [evaluate, ignore]")
	}
}

// alarmPeriods lists the periods an alarm evaluates: its Period, or the
// Period of each MetricStat in a metric-math alarm.
func alarmPeriods(cfg *driver.AlarmConfig) []int {
	if len(cfg.Metrics) == 0 {
		return []int{cfg.Period}
	}

	var out []int

	for i := range cfg.Metrics {
		if ms := cfg.Metrics[i].MetricStat; ms != nil {
			out = append(out, ms.Period)
		}
	}

	return out
}

// validateWindow checks a wall clock window: it needs supported periods and a
// valid time zone.
func validateWindow(cfg *driver.AlarmConfig) error {
	if cfg.EvaluationWindow == nil || !cfg.EvaluationWindow.WallClock {
		return nil
	}

	for _, p := range alarmPeriods(cfg) {
		if !alarmeval.WallClockPeriod(p) {
			return refuse(reasonValidation, "The period "+strconv.Itoa(p)+" is not supported with a WallClockWindow. "+
				"Supported periods are 60, 300, 3600, 86400 and 604800 seconds.")
		}
	}

	if _, err := alarmeval.ParseTimezone(cfg.EvaluationWindow.Timezone); err != nil {
		return refuse(reasonValidation, "Invalid WallClockWindow Timezone '"+cfg.EvaluationWindow.Timezone+
			"'. Specify an IANA time zone or a UTC offset that is a multiple of 5 minutes.")
	}

	return nil
}

// SetAlarmState length limits from the API reference.
const (
	maxStateReasonLen     = 1023
	maxStateReasonDataLen = 4000
)

// validateAlarmState applies the SetAlarmState rules.
func validateAlarmState(state, reason, reasonData string) error {
	if !alarmeval.ValidState(state) {
		return refuse(reasonValidation, "1 validation error detected: Value '"+state+
			"' at 'stateValue' failed to satisfy constraint: Member must satisfy enum value set: [INSUFFICIENT_DATA, ALARM, OK]")
	}

	if utf8.RuneCountInString(reason) > maxStateReasonLen {
		return refuse(reasonValidation, "1 validation error detected: Value at 'stateReason' failed to satisfy constraint: "+
			"Member must have length less than or equal to 1023")
	}

	if reasonData == "" {
		return nil
	}

	if utf8.RuneCountInString(reasonData) > maxStateReasonDataLen {
		return refuse(reasonValidation, "1 validation error detected: Value at 'stateReasonData' failed to satisfy constraint: "+
			"Member must have length less than or equal to 4000")
	}

	if !json.Valid([]byte(reasonData)) {
		return refuse(reasonInvalidFormat, "Data was not syntactically valid JSON")
	}

	return nil
}
