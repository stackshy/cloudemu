package cloudwatch

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

func statEntry(id string, period int, stat string) driver.MetricDataQuery {
	return driver.MetricDataQuery{ID: id, MetricStat: &driver.MetricStat{Namespace: "n", MetricName: "m", Period: period, Stat: stat}}
}

func exprEntry(id, expression string) driver.MetricDataQuery {
	hidden := false

	return driver.MetricDataQuery{ID: id, Expression: expression, ReturnData: &hidden}
}

// TestAlarmRules breaks one PutMetricAlarm rule per row.
func TestAlarmRules(t *testing.T) {
	m := newTestMock()

	row := func(name, reason, message string, change func(c *driver.AlarmConfig)) drivertest.Refusal {
		cfg := driver.AlarmConfig{
			Name: "a", Namespace: "n", MetricName: "m", Period: 60, EvaluationPeriods: 1, Threshold: 1, Stat: "Average",
			ComparisonOperator: "GreaterThanThreshold",
		}
		change(&cfg)

		return drivertest.Refusal{Name: name, Reason: reason, Message: message, Call: func() error { return m.CreateAlarm(t.Context(), cfg) }}
	}
	math := func(name, message string, change func(c *driver.AlarmConfig), queries ...driver.MetricDataQuery) drivertest.Refusal {
		return row("math "+name, reasonValidation, message, func(c *driver.AlarmConfig) {
			c.Namespace, c.MetricName, c.Period, c.Stat, c.Metrics = "", "", 0, "", queries
			if change != nil {
				change(c)
			}
		})
	}
	band := func(c *driver.AlarmConfig) {
		c.Threshold, c.ThresholdMetricID, c.ComparisonOperator = 0, "e1", "GreaterThanUpperThreshold"
	}
	m1 := statEntry("m1", 60, "Sum")

	drivertest.RunRefusals(t, []drivertest.Refusal{
		row("operator", reasonValidation, "Invalid ComparisonOperator: Above", func(c *driver.AlarmConfig) { c.ComparisonOperator = "Above" }),
		row("both statistics", reasonParameterCombination, "Exactly one of Statistic or ExtendedStatistic must be specified.",
			func(c *driver.AlarmConfig) { c.ExtendedStatistic = "p90" }),
		row("no statistic", reasonValidation, "Exactly one of Statistic or ExtendedStatistic must be specified.",
			func(c *driver.AlarmConfig) { c.Stat = "" }),
		row("extended statistic", reasonValidation, "The value p900 for parameter ExtendedStatistic is not supported.",
			func(c *driver.AlarmConfig) { c.Stat, c.ExtendedStatistic = "", "p900" }),
		row("datapoints", reasonValidation, "DatapointsToAlarm must be less than or equal to EvaluationPeriods.",
			func(c *driver.AlarmConfig) { c.DatapointsToAlarm = 2 }),
		row("period", reasonValidation, "Period must be 10, 20, 30 or a multiple of 60", func(c *driver.AlarmConfig) { c.Period = 45 }),
		row("day", reasonValidation, "Metrics cannot be checked across more than a day (EvaluationPeriods * Period must be <= 86400)",
			func(c *driver.AlarmConfig) { c.EvaluationPeriods = 1441 }),
		row("week", reasonValidation, "Metrics cannot be checked across more than a week (EvaluationPeriods * Period must be <= 604800)",
			func(c *driver.AlarmConfig) { c.Period, c.EvaluationPeriods = 3600, 169 }),
		row("low sample", reasonValidation, "1 validation error detected: Value 'skip' at 'evaluateLowSampleCountPercentile' failed to "+
			"satisfy constraint: Member must satisfy enum value set: [evaluate, ignore]",
			func(c *driver.AlarmConfig) { c.EvaluateLowSampleCountPercentile = "skip" }),
		row("wall clock period", reasonValidation, "The period 120 is not supported with a WallClockWindow. "+
			"Supported periods are 60, 300, 3600, 86400 and 604800 seconds.",
			func(c *driver.AlarmConfig) {
				c.Period, c.EvaluationWindow = 120, &driver.EvaluationWindow{WallClock: true}
			}),
		row("time zone", reasonValidation, "Invalid WallClockWindow Timezone 'Mars'. "+
			"Specify an IANA time zone or a UTC offset that is a multiple of 5 minutes.",
			func(c *driver.AlarmConfig) {
				c.EvaluationWindow = &driver.EvaluationWindow{WallClock: true, Timezone: "Mars"}
			}),
		row("no metric", reasonValidation, "For each PutMetricAlarm operation, you must specify either MetricName, "+
			"a Metrics array, or an EvaluationCriteria.", func(c *driver.AlarmConfig) { c.MetricName = "" }),
		math("id", "Invalid metrics list: the id 'M1' must start with a lowercase letter and contain only letters, numbers and underscores.",
			nil, statEntry("M1", 60, "Sum")),
		math("id twice", "Invalid metrics list: the id 'm1' is used more than once.", nil, m1, m1),
		math("empty entry", "Invalid metrics list: the element 'm1' must specify exactly one of MetricStat and Expression.",
			nil, driver.MetricDataQuery{ID: "m1"}),
		math("entry statistic", "Invalid metrics list: the element 'm1' must have a MetricStat Stat.", nil, statEntry("m1", 60, "")),
		math("two series", "Exactly one element of the metrics list should return data.", nil, m1, statEntry("m2", 60, "Sum")),
		math("reference", "Error in expression 'e1': Unrecognized metric 'm2'.", nil, m1, exprEntry("e1", "m2 * 2")),
		math("cycle", "Error in expression 'e1': Circular dependency in the metrics list.", nil,
			m1, exprEntry("e1", "e2 * 2"), exprEntry("e2", "e1 * 2")),
		math("threshold id", "ThresholdMetricId e1 does not match any Id in the metrics list.", band, m1),
		math("no band", "ThresholdMetricId e1 must name an ANOMALY_DETECTION_BAND expression.", band, m1, exprEntry("e1", "m1 * 2")),
		math("band and threshold", "Threshold cannot be used with ThresholdMetricId.",
			func(c *driver.AlarmConfig) {
				band(c)
				c.ThresholdSet = true
			}, m1, exprEntry("e1", "ANOMALY_DETECTION_BAND(m1, 2)")),
	})
}

func TestAlarmStateRules(t *testing.T) {
	m := newTestMock()
	set := func(state, reason, data string) func() error {
		return func() error { return m.SetAlarmStateWithData(t.Context(), "a", state, reason, data) }
	}

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{Name: "state", Reason: reasonValidation, Call: set("FINE", "", ""), Message: "1 validation error detected: Value 'FINE' at " +
			"'stateValue' failed to satisfy constraint: Member must satisfy enum value set: [INSUFFICIENT_DATA, ALARM, OK]"},
		{Name: "reason", Reason: reasonValidation, Call: set("OK", strings.Repeat("r", 1024), ""), Message: "1 validation error detected: " +
			"Value at 'stateReason' failed to satisfy constraint: Member must have length less than or equal to 1023"},
		{Name: "data length", Reason: reasonValidation, Call: set("OK", "", strings.Repeat("1", 4001)), Message: "1 validation error " +
			"detected: Value at 'stateReasonData' failed to satisfy constraint: Member must have length less than or equal to 4000"},
		{Name: "data", Reason: reasonInvalidFormat, Call: set("OK", "", "{"), Message: "Data was not syntactically valid JSON"},
	})
}

func TestDetectorRules(t *testing.T) {
	m := newTestMock()
	now := time.Unix(1700000000, 0)
	dims := map[string]string{}

	for i := range 31 {
		dims["d"+strconv.Itoa(i)] = "v"
	}

	row := func(name, reason, message string, d driver.AnomalyDetector) drivertest.Refusal {
		return drivertest.Refusal{Name: name, Reason: reason, Message: message, Call: func() error { return m.PutAnomalyDetector(t.Context(), d) }}
	}
	valid := driver.AnomalyDetector{Namespace: "n", MetricName: "m", Stat: "Sum"}
	ranges, zone, backwards, many := valid, valid, valid, valid
	ranges.ExcludedTimeRanges = make([]driver.TimeRange, 11)
	zone.MetricTimezone = strings.Repeat("z", 51)
	backwards.ExcludedTimeRanges = []driver.TimeRange{{StartTime: now, EndTime: now}}
	many.Dimensions = dims

	drivertest.RunRefusals(t, []drivertest.Refusal{
		row("namespace", reasonMissingParameter, "The parameter Namespace is required.", driver.AnomalyDetector{}),
		row("no queries", reasonMissingParameter, "The parameter MetricDataQueries is required.",
			driver.AnomalyDetector{Metrics: []driver.MetricDataQuery{}}),
		row("statistic", reasonParameterValue, "The value Median for parameter Stat is not valid.",
			driver.AnomalyDetector{Namespace: "n", MetricName: "m", Stat: "Median"}),
		row("dimensions", reasonParameterValue, "A detector can have at most 30 dimensions.", many),
		row("two series", reasonValidation, "Exactly one element of the metrics list should return data.",
			driver.AnomalyDetector{Metrics: []driver.MetricDataQuery{statEntry("m1", 60, "Sum"), statEntry("m2", 60, "Sum")}}),
		row("band", reasonValidation, "Error in expression 'e1': ANOMALY_DETECTION_BAND cannot be used in an anomaly detector.",
			driver.AnomalyDetector{Metrics: []driver.MetricDataQuery{statEntry("m1", 60, "Sum"), exprEntry("e1", "ANOMALY_DETECTION_BAND(m1, 2)")}}),
		row("ranges", reasonLimitExceeded, "You can specify as many as 10 excluded time ranges.", ranges),
		row("time zone", reasonParameterValue, "The value for parameter MetricTimezone is too long.", zone),
		row("backwards", reasonParameterValue, "Each excluded time range needs a StartTime before its EndTime.", backwards),
		{Name: "delete", Reason: reasonMissingParameter, Message: "The parameter Namespace is required.",
			Call: func() error { return m.DeleteAnomalyDetector(t.Context(), driver.AnomalyDetector{}) }},
	})
}

func TestMetricDataAndDashboardRules(t *testing.T) {
	m := newTestMock()
	err := m.PutMetricData(t.Context(), []driver.MetricDatum{{Namespace: "n", MetricName: "m"}, {Namespace: "n", MetricName: "m", Unit: "Miles"}})

	if err == nil || !strings.Contains(err.Error(), "The parameter MetricData.member.2.Unit must be a value in the set [") {
		t.Errorf("unit: err = %v", err)
	}

	const body = "The field DashboardBody must be a valid JSON object"

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{Name: "body", Reason: reasonParameterInput, Message: body, Call: func() error { return m.PutDashboard(t.Context(), "d", "{") }},
		{Name: "array", Reason: reasonParameterInput, Message: body, Call: func() error { return m.PutDashboard(t.Context(), "d", "[]") }},
	})
}
